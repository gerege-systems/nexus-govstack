/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package packagerunner

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// Against the real Engine: PACKAGE_RUNNER_DOCKER_IMAGE names a small image by
// digest (repository@sha256:…), DOCKER_SOCKET the socket if not the default.
func TestDockerPullsStartsAndRemoves(t *testing.T) {
	image := os.Getenv("PACKAGE_RUNNER_DOCKER_IMAGE")
	if image == "" {
		t.Skip("PACKAGE_RUNNER_DOCKER_IMAGE is not set")
	}
	socket := os.Getenv("DOCKER_SOCKET")
	if socket == "" {
		socket = "/var/run/docker.sock"
	}
	ctx := context.Background()
	d := NewDocker(socket, "", "")
	const name = "nexus-pkg-runner-test"
	_ = d.Remove(ctx, name)
	if err := d.Pull(ctx, image); err != nil {
		t.Fatal(err)
	}
	if err := d.Pull(ctx, "ghcr.io/gerege-systems/does-not-exist@sha256:0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Error("pulling an image that does not exist reported success")
	}
	if err := d.Start(ctx, Container{Name: name, Image: image, Network: "bridge", Env: []string{"A=b"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.Remove(ctx, name); err != nil {
		t.Fatal(err)
	}
	if err := d.Remove(ctx, name); err != nil {
		t.Errorf("removing what is already gone: %v", err)
	}
}

// A digest the daemon already holds is not pulled again; one it lacks is.
func TestDockerPullSkipsADigestTheDaemonHolds(t *testing.T) {
	// A short path: a unix socket's is limited (104 bytes on macOS), which t.TempDir exceeds.
	dir, err := os.MkdirTemp("/tmp", "pr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "d.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	const held = "ghcr.io/gerege-systems/x@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	pulls := 0
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/images/"+held+"/json":
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodPost && r.URL.Path == "/images/create":
			pulls++
			_, _ = w.Write([]byte(`{"status":"done"}`))
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	d := NewDocker(socket, "", "")
	if err := d.Pull(context.Background(), held); err != nil || pulls != 0 {
		t.Fatalf("held digest: err=%v pulls=%d, want no pull", err, pulls)
	}
	if err := d.Pull(context.Background(), "ghcr.io/gerege-systems/x@sha256:"+strings.Repeat("2", 64)); err != nil || pulls != 1 {
		t.Fatalf("missing digest: err=%v pulls=%d, want one pull", err, pulls)
	}
}

// What every package's container had before apps.isolation, and keeps under
// either mode: nothing to escalate to, a read-only root, bounded processes.
func lockedDown(t *testing.T, host map[string]any) {
	t.Helper()
	if drop, _ := host["CapDrop"].([]string); !slices.Equal(drop, []string{"ALL"}) {
		t.Errorf("capabilities dropped: %v", drop)
	}
	if opts, _ := host["SecurityOpt"].([]string); !slices.Contains(opts, "no-new-privileges") {
		t.Errorf("security options: %v", opts)
	}
	if host["ReadonlyRootfs"] != true {
		t.Error("the root filesystem is writable")
	}
	if tmpfs, _ := host["Tmpfs"].(map[string]string); tmpfs["/tmp"] == "" {
		t.Errorf("no writable /tmp: %v", tmpfs)
	}
	if host["PidsLimit"] != packagePids {
		t.Errorf("pids: %v", host["PidsLimit"])
	}
}

// Under enforce a package's container runs as nobody in particular, within its
// memory (no swap past it) and CPU.
func TestUnderEnforceAPackageContainerRunsAsNonRootWithinItsLimits(t *testing.T) {
	user, memory, swap, cpus := containerFor(nil, true)
	spec := containerSpec(Container{Name: "n", Image: "ghcr.io/x/y@sha256:" + strings.Repeat("a", 64), Network: "net",
		User: user, Memory: memory, MemorySwap: swap, NanoCPUs: cpus})
	host, _ := spec["HostConfig"].(map[string]any)
	if user, _ := spec["User"].(string); user != packageUser {
		t.Errorf("the container runs as %q", user)
	}
	lockedDown(t, host)
	if host["Memory"] != int64(defaultMemoryMB)<<20 || host["MemorySwap"] != host["Memory"] ||
		host["NanoCpus"] != int64(defaultMilliCPU)*1_000_000 {
		t.Errorf("limits: memory %v swap %v cpus %v", host["Memory"], host["MemorySwap"], host["NanoCpus"])
	}
	spec = containerSpec(Container{Memory: 1 << 30, MemorySwap: 1 << 30, NanoCPUs: 2_000_000_000})
	host, _ = spec["HostConfig"].(map[string]any)
	if host["Memory"] != int64(1<<30) || host["NanoCpus"] != int64(2_000_000_000) {
		t.Errorf("a container's own limits were not applied: memory %v cpus %v", host["Memory"], host["NanoCpus"])
	}
}

// Under warn — the default — a container keeps its image's user and the limits
// it had before the rule, unless its manifest names a figure; what was locked
// down before stays locked down.
func TestUnderWarnAPackageContainerKeepsWhatItHad(t *testing.T) {
	user, memory, swap, cpus := containerFor(&catalog.PackageSpec{}, false)
	spec := containerSpec(Container{User: user, Memory: memory, MemorySwap: swap, NanoCPUs: cpus})
	host, _ := spec["HostConfig"].(map[string]any)
	if _, set := spec["User"]; set {
		t.Errorf("under warn the image's user was replaced with %v", spec["User"])
	}
	lockedDown(t, host)
	if host["Memory"] != int64(defaultMemoryMB)<<20 {
		t.Errorf("memory %v, want the default as before", host["Memory"])
	}
	for _, key := range []string{"MemorySwap", "NanoCpus"} {
		if v, set := host[key]; set {
			t.Errorf("under warn %s was set to %v; it was Docker's before the rule", key, v)
		}
	}

	user, memory, swap, cpus = containerFor(&catalog.PackageSpec{MemoryMB: 1024, MilliCPU: 2000}, false)
	if user != "" || memory != 1024<<20 || swap != memory || cpus != 2_000_000_000 {
		t.Errorf("a manifest's own figures under warn: user %q memory %d swap %d cpus %d", user, memory, swap, cpus)
	}
	if declaresLimits(&catalog.PackageSpec{MemoryMB: 1024}) || !declaresLimits(&catalog.PackageSpec{MemoryMB: 1024, MilliCPU: 500}) {
		t.Error("declaresLimits wants both figures")
	}
}

// A manifest moves its limits within the caps; one that names none gets the defaults.
func TestAManifestSetsItsLimitsWithinTheCaps(t *testing.T) {
	for _, tc := range []struct {
		spec           *catalog.PackageSpec
		memory, nanoCU int64
	}{
		{&catalog.PackageSpec{}, defaultMemoryMB << 20, defaultMilliCPU * 1_000_000},
		{&catalog.PackageSpec{MemoryMB: 1024, MilliCPU: 2000}, 1024 << 20, 2_000_000_000},
		{&catalog.PackageSpec{MemoryMB: 1 << 20, MilliCPU: 1 << 20},
			int64(catalog.MaxPackageMemoryMB) << 20, int64(catalog.MaxPackageMilliCPU) * 1_000_000},
	} {
		memory, nanoCPUs := limits(tc.spec)
		if memory != tc.memory || nanoCPUs != tc.nanoCU {
			t.Errorf("limits(%+v) = %d, %d; want %d, %d", *tc.spec, memory, nanoCPUs, tc.memory, tc.nanoCU)
		}
	}
}
