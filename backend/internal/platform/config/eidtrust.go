package config

import (
	"fmt"
	"log/slog"
	"os"
	"strings"

	eidrp "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
)

// PEMFromEnv reads a PEM blob from either an inline variable or a file path.
// A container orchestrator usually mounts a key as a file, while a plain
// docker-compose deployment passes it inline; supporting both avoids forcing
// one shape of secret management. The inline form wins; an unreadable file
// reads as unset.
func PEMFromEnv(inlineVar, fileVar string) []byte {
	if inline := strings.TrimSpace(os.Getenv(inlineVar)); inline != "" {
		// Escaped newlines survive a round trip through most secret stores far
		// better than real ones do.
		return []byte(strings.ReplaceAll(inline, `\n`, "\n"))
	}
	if path := strings.TrimSpace(os.Getenv(fileVar)); path != "" {
		// #nosec G304 -- an operator-set path to their own certificate or key;
		// nothing in a request contributes to it.
		if raw, err := os.ReadFile(path); err == nil {
			return raw
		}
	}
	return nil
}

// EIDTrustStoreFromEnv is the one builder of the chain e-ID sign-in and e-ID
// signing verify against: the embedded national chain, plus EID_ROOT_CA_PEM /
// _FILE for a staging CA, with EID_CITIZEN_ISSUER_SKIS replacing the
// citizen-issuer allowlist. An unusable extra anchor or SKI list is logged
// (prefixed with logPrefix) and skipped; only the embedded chain failing is an
// error. Production does not get that far with one: ValidateProduction asks
// eidTrustEnvError first.
func EIDTrustStoreFromEnv(logPrefix string) (*eidrp.TrustStore, error) {
	trust, err := eidrp.DefaultTrustStore()
	if err != nil {
		return nil, err
	}
	if err := applyEIDTrustEnv(trust); err != nil {
		slog.Error(logPrefix+": "+err.Error()+"; continuing without it", "error", err)
	}
	return trust, nil
}

// applyEIDTrustEnv adds the env's anchors and citizen issuers to trust,
// stopping at the first that is unusable — a file that cannot be read included,
// which PEMFromEnv alone reads as unset.
func applyEIDTrustEnv(trust *eidrp.TrustStore) error {
	if extra := PEMFromEnv("EID_ROOT_CA_PEM", "EID_ROOT_CA_FILE"); len(extra) > 0 {
		if err := trust.AddPEM(extra); err != nil {
			return fmt.Errorf("EID_ROOT_CA_PEM/_FILE not usable: %w", err)
		}
	} else if path := strings.TrimSpace(os.Getenv("EID_ROOT_CA_FILE")); path != "" {
		return fmt.Errorf("EID_ROOT_CA_FILE %q could not be read", path)
	}
	if raw := strings.TrimSpace(os.Getenv("EID_CITIZEN_ISSUER_SKIS")); raw != "" {
		if err := trust.SetCitizenIssuers(raw); err != nil {
			return fmt.Errorf("EID_CITIZEN_ISSUER_SKIS not usable: %w", err)
		}
	}
	return nil
}

// eidTrustEnvError is applyEIDTrustEnv against a fresh embedded chain, for the
// production check.
func eidTrustEnvError() error {
	trust, err := eidrp.DefaultTrustStore()
	if err != nil {
		return err
	}
	return applyEIDTrustEnv(trust)
}
