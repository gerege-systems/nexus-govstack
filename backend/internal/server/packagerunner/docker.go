/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package packagerunner

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// Container is one package version as Docker runs it.
type Container struct {
	Name    string
	Image   string
	Network string
	Env     []string
	Labels  map[string]string
	// User is who its processes run as; empty is the image's own USER.
	User string
	// Memory (bytes) bounds the container; zero is the default. MemorySwap
	// (memory plus swap, bytes) and NanoCPUs are left to Docker when zero.
	// containerFor decides all four.
	Memory, MemorySwap, NanoCPUs int64
}

// What a package's container is given unless its manifest asks otherwise
// (package.memory_mb, package.milli_cpu, within catalog's bounds).
const (
	defaultMemoryMB = 512
	defaultMilliCPU = 1000
	packagePids     = 256
)

// packageUser is who a package's processes run as under apps.isolation =
// enforce, whatever its image says: not root. 65532 is distroless's "nonroot";
// an image needs no passwd entry for it. What a package may write is /tmp
// (docs/PACKAGES.md).
const packageUser = "65532:65532"

// limits is what spec may use: its own figures, held to catalog's caps, or the
// defaults where it names none.
func limits(spec *catalog.PackageSpec) (memory, nanoCPUs int64) {
	mb, milli := defaultMemoryMB, defaultMilliCPU
	if spec != nil && spec.MemoryMB > 0 {
		mb = min(spec.MemoryMB, catalog.MaxPackageMemoryMB)
	}
	if spec != nil && spec.MilliCPU > 0 {
		milli = min(spec.MilliCPU, catalog.MaxPackageMilliCPU)
	}
	return int64(mb) << 20, int64(milli) * 1_000_000
}

// containerFor is who a package's container runs as and what it may use,
// as settings.AppsIsolation holds it.
//
// Enforced: packageUser, and limits with no swap past the memory. Warned —
// the default, until distributions have moved their images — the image's own
// USER and the limits a container had before the rule (the default memory,
// Docker's swap, no CPU bound), except a figure the manifest itself names,
// which applies as it would under enforce. Either way containerSpec keeps the
// capabilities dropped, no-new-privileges, the read-only root and the pid
// bound, which every container had before the rule.
func containerFor(spec *catalog.PackageSpec, enforce bool) (user string, memory, swap, nanoCPUs int64) {
	memory, nanoCPUs = limits(spec)
	if enforce {
		return packageUser, memory, memory, nanoCPUs
	}
	if spec != nil && spec.MemoryMB > 0 {
		swap = memory
	}
	if spec == nil || spec.MilliCPU <= 0 {
		nanoCPUs = 0
	}
	return "", memory, swap, nanoCPUs
}

// declaresLimits reports whether a manifest names both its limits: a package
// built for the container rule (docs/PACKAGES.md), which warn need not report.
func declaresLimits(spec *catalog.PackageSpec) bool {
	return spec != nil && spec.MemoryMB > 0 && spec.MilliCPU > 0
}

// Engine is the part of Docker the runner uses.
type Engine interface {
	Pull(ctx context.Context, image string) error
	Start(ctx context.Context, c Container) error
	Remove(ctx context.Context, name string) error
}

// Docker speaks the Engine API over its unix socket with the standard
// library: three calls do not justify the Docker SDK and its dependency tree.
type Docker struct {
	http *http.Client
	// auth is the X-Registry-Auth header for pulls, empty for public images.
	// ponytail: one credential for every registry; per-registry when a second
	// publisher's registry appears.
	auth string
}

// NewDocker connects to the socket at path (/var/run/docker.sock). user and
// token, when set, authenticate every pull.
func NewDocker(path, user, token string) *Docker {
	d := &Docker{http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}}
	if user != "" || token != "" {
		raw, _ := json.Marshal(map[string]string{"username": user, "password": token})
		d.auth = base64.URLEncoding.EncodeToString(raw)
	}
	return d
}

// engineAPI is unversioned on purpose: the daemon then speaks its own current
// API version. A pinned one ages out — v1.43 was refused by a Docker that
// requires at least 1.44 (enotary.mn, 2026-10-25).
const engineAPI = "http://docker"

func (d *Docker) do(ctx context.Context, method, path string, body any, header map[string]string) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, engineAPI+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return d.http.Do(req)
}

func engineError(res *http.Response, what string) error {
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	var msg struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &msg) == nil && msg.Message != "" {
		return fmt.Errorf("%s: %s", what, msg.Message)
	}
	return fmt.Errorf("%s: docker answered %d", what, res.StatusCode)
}

// Pull fetches image (repository@sha256:…). The Engine streams progress as
// JSON lines and reports a failed pull inside that stream with a 200, so the
// stream is read to the end and searched.
//
// An image pinned by digest that the daemon already holds is that image, byte
// for byte, so it is not fetched again: a restart or a second version beside
// it needs neither the registry nor its credential.
func (d *Docker) Pull(ctx context.Context, image string) error {
	if strings.Contains(image, "@sha256:") {
		if res, err := d.do(ctx, http.MethodGet, "/images/"+image+"/json", nil, nil); err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return nil
			}
		}
	}
	header := map[string]string{}
	if d.auth != "" {
		header["X-Registry-Auth"] = d.auth
	}
	res, err := d.do(ctx, http.MethodPost, "/images/create?fromImage="+url.QueryEscape(image), nil, header)
	if err != nil {
		return fmt.Errorf("pull %s: %w", image, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return engineError(res, "pull "+image)
	}
	dec := json.NewDecoder(res.Body)
	for {
		var line struct {
			Error string `json:"error"`
		}
		if err := dec.Decode(&line); err == io.EOF {
			return nil
		} else if err != nil {
			return fmt.Errorf("pull %s: %w", image, err)
		}
		if line.Error != "" {
			return fmt.Errorf("pull %s: %s", image, line.Error)
		}
	}
}

// containerSpec is c as the Engine creates it, locked down: no capabilities,
// no privilege escalation, read-only root with a writable /tmp, bounded memory
// and processes, no published port — only the runner's network reaches it —
// and, as containerFor decides, a user that is not root, no swap past the
// memory and a CPU bound.
func containerSpec(c Container) map[string]any {
	memory, _ := limits(nil)
	if c.Memory > 0 {
		memory = c.Memory
	}
	host := map[string]any{
		"NetworkMode":    c.Network,
		"RestartPolicy":  map[string]string{"Name": "unless-stopped"},
		"CapDrop":        []string{"ALL"},
		"SecurityOpt":    []string{"no-new-privileges"},
		"ReadonlyRootfs": true,
		"Tmpfs":          map[string]string{"/tmp": "rw,size=64m"},
		"Memory":         memory,
		"PidsLimit":      packagePids,
	}
	if c.MemorySwap > 0 {
		host["MemorySwap"] = c.MemorySwap
	}
	if c.NanoCPUs > 0 {
		host["NanoCpus"] = c.NanoCPUs
	}
	spec := map[string]any{
		"Image":      c.Image,
		"Env":        c.Env,
		"Labels":     c.Labels,
		"HostConfig": host,
	}
	if c.User != "" {
		spec["User"] = c.User
	}
	return spec
}

// Start creates and starts c (containerSpec).
func (d *Docker) Start(ctx context.Context, c Container) error {
	res, err := d.do(ctx, http.MethodPost, "/containers/create?name="+url.QueryEscape(c.Name), containerSpec(c), nil)
	if err != nil {
		return fmt.Errorf("create %s: %w", c.Name, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusCreated {
		return engineError(res, "create "+c.Name)
	}
	start, err := d.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(c.Name)+"/start", nil, nil)
	if err != nil {
		return fmt.Errorf("start %s: %w", c.Name, err)
	}
	defer func() { _ = start.Body.Close() }()
	if start.StatusCode != http.StatusNoContent && start.StatusCode != http.StatusNotModified {
		return engineError(start, "start "+c.Name)
	}
	return nil
}

// Remove stops and deletes a container. One that does not exist is gone
// already, which is what was asked.
func (d *Docker) Remove(ctx context.Context, name string) error {
	res, err := d.do(ctx, http.MethodDelete, "/containers/"+url.PathEscape(name)+"?force=true", nil, nil)
	if err != nil {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusNoContent && res.StatusCode != http.StatusNotFound {
		return engineError(res, "remove "+name)
	}
	return nil
}

// containerName is where a version runs: one container per version, so the
// old one keeps serving while the new one proves itself. It starts with the
// runner's network because names are per Docker host, and two deployments on
// one host each run their own copy of an app: without it each runner removed
// the other's container as a leftover and took its name.
func (r *Runner) containerName(slug, version string) string {
	return r.Network + "-pkg-" + slug + "-" + strings.NewReplacer(".", "-", "+", "-").Replace(version)
}
