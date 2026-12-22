package canary

import (
	"github.com/gerege-systems/nexus-govstack/backend/pkg/host"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// A distribution's main.go, as the compiler sees it: every field of
// host.Options set, and Run called with them. pkg/host is a thin door to
// internal/server since 2026-10-30; this is what says the door kept its shape.
var (
	_ = host.Options{
		Modules:            func(nexus.Platform) {},
		DefaultApps:        []string{"io.example.app"},
		DefaultSandboxApps: []string{},
		Version:            "0.0.0",
	}
	_ func(host.Options) error = host.Run
)
