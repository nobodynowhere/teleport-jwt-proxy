//go:build mage

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Pin the unmodified upstream source, independently of the adapter release.
// Changing either value requires reviewing the new release and its dependencies.
const (
	dexVersion       = "v2.46.1"
	dexArchiveSHA256 = "05e2e149b53f9876269362fefa9061b4b1abd3d5437f23247d79e44a77ac487d"
	dexURL           = "https://codeload.github.com/dexidp/dex/tar.gz/refs/tags/" + dexVersion
)

// BuildDex compiles pinned upstream Dex for Linux AMD64 using Go 1.27.5.
// CGO is disabled: PostgreSQL works, but CGO-based SQLite is not supported.
func BuildDex() error {
	if err := invalidateReleaseChecksums(); err != nil {
		return err
	}
	if err := os.MkdirAll("bin", 0755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "teleport-dex-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	fmt.Printf("Fetching Dex %s (pinned SHA-256)\n", dexVersion)
	if err := fetchDex(tmp); err != nil {
		return err
	}
	src := filepath.Join(tmp, "dex-"+strings.TrimPrefix(dexVersion, "v"))
	out := filepath.Join(tmp, "dex")
	env := map[string]string{"GOOS": "linux", "GOARCH": "amd64", "CGO_ENABLED": "0", "GOAMD64": "v1"}
	fmt.Printf("Building Dex %s (linux/amd64, %s)\n", dexVersion, targetToolchain)
	if err := runGoIn(src, env, "build", "-mod=readonly", "-trimpath", "-ldflags", "-s -w -X main.version="+dexVersion, "-o", out, "./cmd/dex"); err != nil {
		return fmt.Errorf("build Dex: %w", err)
	}
	if err := runGoIn(src, env, "mod", "verify"); err != nil {
		return err
	}
	licenses := filepath.Join(tmp, "licenses")
	if err := collectDexLicenses(src, licenses, env); err != nil {
		return err
	}
	if err := copyFile(out, filepath.Join("bin", "dex"), 0755); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join("bin", "dex-licenses")); err != nil {
		return err
	}
	if err := copyTree(licenses, filepath.Join("bin", "dex-licenses")); err != nil {
		return err
	}
	if err := writeChecksum(filepath.Join("bin", "dex"), filepath.Join("bin", "dex.sha256")); err != nil {
		return err
	}
	fmt.Printf("Built bin/dex (%s, %s)\n", dexVersion, targetToolchain)
	return nil
}

func fetchDex(dest string) error {
	client := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return errors.New("unexpected redirect from pinned Dex source URL")
	}}
	r, err := client.Get(dexURL)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return fmt.Errorf("Dex source download HTTP %d", r.StatusCode)
	}
	const maxArchive = 32 << 20
	data, err := io.ReadAll(io.LimitReader(r.Body, maxArchive+1))
	if err != nil {
		return err
	}
	if len(data) > maxArchive {
		return errors.New("Dex source archive exceeds size limit")
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != dexArchiveSHA256 {
		return errors.New("Dex source SHA-256 mismatch; refusing to build")
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	root := "dex-" + strings.TrimPrefix(dexVersion, "v")
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		// GitHub source tarballs include a global PAX metadata header.
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name := filepath.FromSlash(strings.TrimSuffix(h.Name, "/"))
		if !filepath.IsLocal(name) || name != root && !strings.HasPrefix(name, root+string(filepath.Separator)) || filepath.Clean(name) != name {
			return fmt.Errorf("unexpected source archive path: %q", h.Name)
		}
		p := filepath.Join(dest, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += h.Size
			if total > 256<<20 {
				return errors.New("Dex source expansion exceeds size limit")
			}
			if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
				return err
			}
			f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
			if err != nil {
				return err
			}
			_, cp := io.Copy(f, tr)
			closeErr := f.Close()
			if cp != nil {
				return cp
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return fmt.Errorf("unsupported entry in source archive: %q", h.Name)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, root, "go.mod")); err != nil {
		return err
	}
	return nil
}

// Collect license/notice files from the actual linked Go modules. Retain a
// module inventory even if a module does not expose a root-level license file.
func collectDexLicenses(src, dst string, env map[string]string) error {
	type module struct {
		Path, Version, Dir string
		Replace            *module
	}
	type pkg struct{ Module *module }
	cmd := goCommand(src, env, "list", "-mod=readonly", "-deps", "-json", "./cmd/dex")
	cmd.Stderr = os.Stderr
	raw, err := cmd.Output()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0755); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	seen := map[string]bool{}
	var inventory strings.Builder
	for {
		var p pkg
		err := d.Decode(&p)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		m := p.Module
		if m == nil || seen[m.Path] {
			continue
		}
		seen[m.Path] = true
		dir := m.Dir
		if m.Replace != nil && m.Replace.Dir != "" {
			dir = m.Replace.Dir
		}
		if dir == "" {
			return fmt.Errorf("no source directory for %s", m.Path)
		}
		name := strings.ReplaceAll(m.Path, "/", "__")
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		n := 0
		for _, e := range entries {
			base := strings.ToUpper(e.Name())
			// Do not mistake source such as notice_test.go for a notice.
			if e.Type().IsRegular() && !strings.HasSuffix(base, ".GO") && (strings.HasPrefix(base, "LICENSE") || strings.HasPrefix(base, "LICENCE") || strings.HasPrefix(base, "NOTICE") || strings.HasPrefix(base, "COPYING") || strings.HasPrefix(base, "COPYRIGHT")) {
				to := filepath.Join(dst, name, e.Name())
				if err := copyFile(filepath.Join(dir, e.Name()), to, 0644); err != nil {
					return err
				}
				n++
			}
		}
		fmt.Fprintf(&inventory, "%s %s (%d license/notice files)\n", m.Path, m.Version, n)
	}
	return os.WriteFile(filepath.Join(dst, "MODULES.txt"), []byte("Dex "+dexVersion+"\n"+inventory.String()), 0644)
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.CreateTemp(filepath.Dir(dst), ".copy-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	defer f.Close()
	if _, err = io.Copy(f, in); err != nil {
		return err
	}
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unexpected license entry: %s", path)
		}
		return copyFile(path, target, 0644)
	})
}

func invalidateReleaseChecksums() error {
	err := os.Remove(filepath.Join("bin", "SHA256SUMS"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func releaseChecksums() error {
	var buf bytes.Buffer
	for _, name := range []string{application, "dex"} {
		p := filepath.Join("bin", name)
		if err := writeChecksum(p, p+".sha256"); err != nil {
			return err
		}
		line, err := os.ReadFile(p + ".sha256")
		if err != nil {
			return err
		}
		buf.Write(line)
	}
	return os.WriteFile(filepath.Join("bin", "SHA256SUMS"), buf.Bytes(), 0644)
}
