//go:build mage

package main

import (
	"archive/tar"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	nfpmTool  = "github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.2"
	helmTool  = "helm.sh/helm/v3/cmd/helm@v3.22.2"
	craneTool = "github.com/google/go-containerregistry/cmd/crane@v0.20.7"
	// gcr.io/distroless/static-debian12:nonroot, linux/amd64.
	imageBase  = "gcr.io/distroless/static-debian12@sha256:52dcfbabb7457ea47c82f6e13af8c8a4a1d9f7b0145142b3ecab20f2b888411d"
	rpmRelease = "1.el9"
)

// Release builds the OL9 RPM and Kubernetes artifacts. Use -skipcontainer to skip the image and Helm chart.
func Release(skipContainer *bool) error {
	if skipContainer != nil && *skipContainer {
		return RPM()
	}
	return publish(packageRPM, packageHelm)
}

// RPM builds a single Oracle Linux 9 RPM with the proxy and pinned Dex.
func RPM() error { return publish(packageRPM) }

// Helm builds the chart and a local image archive for both containers.
func Helm() error { return publish(packageHelm) }

func publish(packagers ...func(string) error) error {
	for _, step := range []func() error{Verify, BuildLinux, BuildDex, releaseChecksums} {
		if err := step(); err != nil {
			return err
		}
	}
	if err := os.MkdirAll("dist", 0755); err != nil {
		return err
	}
	// Do not publish a partial build if any packaging step fails.
	stage, err := os.MkdirTemp("dist", ".stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	for _, pkg := range packagers {
		if err := pkg(stage); err != nil {
			return err
		}
	}
	files, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	for _, f := range files {
		path := filepath.Join(stage, f.Name())
		if err := writeChecksum(path, path+".sha256"); err != nil {
			return err
		}
	}
	for _, f := range files {
		for _, suffix := range []string{"", ".sha256"} {
			name := f.Name() + suffix
			if err := os.Rename(filepath.Join(stage, name), filepath.Join("dist", name)); err != nil {
				return err
			}
		}
		fmt.Println("Release:", filepath.Join("dist", f.Name()))
	}
	return nil
}

func packageRPM(stage string) error {
	out := fmt.Sprintf("%s-%s-%s.x86_64.rpm", application, releaseVersion, rpmRelease)
	return runGo(map[string]string{"RPM_VERSION": releaseVersion, "RPM_RELEASE": rpmRelease},
		"run", nfpmTool, "package", "--packager", "rpm", "--config", "nfpm.yaml", "--target", filepath.Join(stage, out))
}

func packageHelm(stage string) error {
	const source = "deploy/kubernetes/chart"
	const example = "proxyConfig=examples/proxy.yaml"
	const kubeVersion = "1.33.0"
	// Package the public examples alongside the chart for offline setup.
	work, err := os.MkdirTemp("", "teleport-chart-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	chart := filepath.Join(work, application)
	if err := copyTree(source, chart); err != nil {
		return err
	}
	for _, file := range []string{
		"examples/proxy.yaml", "examples/dex.yaml", "examples/teleport-apps.yaml", "examples/openbao.md",
		"README.md", "BUILD-TESTS.md", "deploy/kubernetes/README.md", "deploy/systemd/README.md",
	} {
		if err := copyFile(file, filepath.Join(chart, file), 0644); err != nil {
			return err
		}
	}
	common := []string{"--kube-version", kubeVersion, "--set-file", example, "--set", "image.repository=localhost/" + application}
	if err := runGo(nil, append([]string{"run", helmTool, "lint", chart, "--strict"}, common...)...); err != nil {
		return err
	}
	if err := runGo(nil, "run", helmTool, "package", chart, "--version", releaseVersion, "--app-version", releaseVersion, "-d", stage); err != nil {
		return err
	}
	packaged := filepath.Join(stage, application+"-"+releaseVersion+".tgz")
	render := goCommand("", nil, append([]string{"run", helmTool, "template", "test", packaged}, common...)...)
	render.Stderr = os.Stderr
	if err := render.Run(); err != nil {
		return err
	}
	layer := filepath.Join(work, "layer.tar")
	if err := imageLayer(layer); err != nil {
		return err
	}
	archive := filepath.Join(stage, application+"-"+releaseVersion+"-linux-amd64.image.tar")
	if err := runGo(nil, "run", craneTool, "mutate", imageBase, "--platform", "linux/amd64", "--workdir", "/",
		"--append", layer, "--user", "65532:65532", "--entrypoint", "/usr/bin/"+application,
		"--tag", "localhost/"+application+":"+releaseVersion,
		"--output", archive); err != nil {
		return err
	}
	return runGo(nil, "run", craneTool, "validate", "--tarball", archive)
}

// imageLayer packages only the release binaries and their license notices.
// The chart selects a distinct executable and UID for each container.
func imageLayer(path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	tw := tar.NewWriter(f)
	for _, item := range []struct{ src, dst string }{
		{"bin/" + application, "usr/bin/" + application},
		{"bin/dex", "usr/bin/dex"},
		{"THIRD_PARTY_LICENSES", "usr/share/licenses/" + application + "/proxy"},
		{"bin/dex-licenses", "usr/share/licenses/" + application + "/dex"},
	} {
		err := filepath.WalkDir(item.src, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("unexpected file in image: %s", p)
			}
			rel, err := filepath.Rel(item.src, p)
			if err != nil {
				return err
			}
			h := tar.Header{Name: filepath.ToSlash(filepath.Join(item.dst, rel)), Mode: 0644, Size: info.Size()}
			if p == item.src {
				h.Mode = 0755
			}
			if err := tw.WriteHeader(&h); err != nil {
				return err
			}
			src, err := os.Open(p)
			if err != nil {
				return err
			}
			defer src.Close()
			_, err = io.Copy(tw, src)
			return err
		})
		if err != nil {
			return err
		}
	}
	return tw.Close()
}
