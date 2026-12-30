//go:build mage

package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	application     = "teleport-jwt-proxy"
	releaseVersion  = "0.4.0"
	targetToolchain = "go1.27.5"
)

var Default = Build

// Build compiles the application for the current platform into bin/GOOS-GOARCH.
func Build() error {
	return build(runtime.GOOS, runtime.GOARCH, filepath.Join("bin", runtime.GOOS+"-"+runtime.GOARCH, executable(runtime.GOOS)))
}

// BuildLinux compiles the statically linked Linux AMD64 distribution binary.
func BuildLinux() error {
	if err := invalidateReleaseChecksums(); err != nil {
		return err
	}
	return build("linux", "amd64", filepath.Join("bin", application))
}

// Test runs all unit and HTTP-handler tests with the pinned Go toolchain.
func Test() error {
	return runGo(nil, "test", "-count=1", "./...")
}

// Race runs tests using the Go race detector (native platform, CGO required).
func Race() error {
	return runGo(map[string]string{"CGO_ENABLED": "1"}, "test", "-race", "-count=1", "./...")
}

// Vet runs Go's static analysis.
func Vet() error {
	return runGo(nil, "vet", "./...")
}

// Fmt formats the root application, Mage file, and internal Go source.
func Fmt() error {
	if err := runGo(nil, "fmt", "./..."); err != nil {
		return err
	}
	return runGo(nil, "fmt", "magefile.go", "mage_dex.go", "mage_release.go")
}

// Verify checks dependency integrity, runs tests, and runs static analysis.
func Verify() error {
	if err := runGo(nil, "mod", "verify"); err != nil {
		return err
	}
	if err := Test(); err != nil {
		return err
	}
	return Vet()
}

// Clean removes generated build and release artifacts.
func Clean() error {
	if err := os.RemoveAll("bin"); err != nil {
		return err
	}
	return os.RemoveAll("dist")
}

func executable(goos string) string {
	if goos == "windows" {
		return application + ".exe"
	}
	return application
}

func build(goos, goarch, output string) error {
	if err := os.MkdirAll(filepath.Dir(output), 0755); err != nil {
		return err
	}
	env := map[string]string{"GOOS": goos, "GOARCH": goarch, "CGO_ENABLED": "0"}
	// Always compile the expected root main package, excluding magefile.go.
	if err := runGo(env, "build", "-buildvcs=false", "-trimpath",
		"-ldflags", "-s -w -X main.version="+releaseVersion, "-o", output, "."); err != nil {
		return err
	}
	checksumName := "SHA256SUMS"
	if filepath.Dir(output) == "bin" {
		checksumName = application + ".sha256"
	}
	if err := writeChecksum(output, filepath.Join(filepath.Dir(output), checksumName)); err != nil {
		return err
	}
	fmt.Printf("Built %s (%s/%s, %s)\n", output, goos, goarch, targetToolchain)
	return nil
}

func runGo(overrides map[string]string, args ...string) error {
	return runGoIn("", overrides, args...)
}

func runGoIn(dir string, overrides map[string]string, args ...string) error {
	cmd := goCommand(dir, overrides, args...)
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	return cmd.Run()
}

func goCommand(dir string, overrides map[string]string, args ...string) *exec.Cmd {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	env := map[string]string{"GOTOOLCHAIN": targetToolchain, "GOFLAGS": "-buildvcs=false", "GOWORK": "off"}
	for k, v := range overrides {
		env[k] = v
	}
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if _, replace := env[key]; !replace {
			cmd.Env = append(cmd.Env, value)
		}
	}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	return cmd
}

func writeChecksum(path, checksumPath string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	return os.WriteFile(checksumPath, []byte(fmt.Sprintf("%x  %s\n", h.Sum(nil), filepath.Base(path))), 0644)
}
