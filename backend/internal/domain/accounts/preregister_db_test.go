package accounts

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

func testRegNumber() string { return fmt.Sprintf("АБ%08d", time.Now().UnixNano()%100000000) }

// An operator files somebody by register number on a private platform; when
// that person first signs in with e-ID — civil ID and all — they land in the
// account the operator made, and the e-ID link fills in the rest.
func TestAPreRegisteredUserSignsInByRegisterNumber(t *testing.T) {
	server, pool := accessModeServer(t, settings.AccessPrivate)
	t.Setenv("EID_RP_SECRET", "test-linking-key")
	ctx := context.Background()
	reg := testRegNumber()

	if _, _, err := server.PreRegisterEIDUser(ctx, "12345", "Бат", ""); !errors.Is(err, ErrInvalidRegNumber) {
		t.Fatalf("a bad register number answered %v", err)
	}
	userID, existed, err := server.PreRegisterEIDUser(ctx, " "+reg+" ", "Дорж Бат", "")
	if err != nil || existed {
		t.Fatalf("pre-register: %v (existed %v)", err, existed)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})
	again, existed, err := server.PreRegisterEIDUser(ctx, reg, "Дорж Бат", "")
	if err != nil || !existed || again != userID {
		t.Fatalf("filing the same register number again gave %s, %v, %v", again, existed, err)
	}

	identity := &kerneleid.EIDIdentity{CivilID: fmt.Sprintf("ЖИТ%d", time.Now().UnixNano()), RegNumber: reg, FirstName: "Бат", LastName: "Дорж"}
	signedIn, _, err := server.ResolveOrProvisionEIDUser(ctx, identity)
	if err != nil {
		t.Fatalf("the pre-registered person could not sign in on a private platform: %v", err)
	}
	if signedIn != userID {
		t.Fatalf("e-ID sign-in landed in %s, not the pre-registered %s", signedIn, userID)
	}
	if err := server.LinkEIDIdentityStrict(ctx, userID, identity); err != nil {
		t.Fatalf("link: %v", err)
	}
	var civil, etsi string
	if err := pool.QueryRow(ctx, `SELECT civil_id, user_etsi FROM registry.user_eid_identities WHERE user_id = $1::uuid`,
		userID).Scan(&civil, &etsi); err != nil {
		t.Fatalf("read the link: %v", err)
	}
	if civil != identity.CivilID || etsi != kerneleid.UserEtsi(identity.CivilID) {
		t.Fatalf("the link was not filled in: civil %q etsi %q", civil, etsi)
	}

	// Filled in, it is matched by e-ID like anybody else — and a different
	// citizen carrying the same register number is no longer matched by it.
	other := &kerneleid.EIDIdentity{CivilID: fmt.Sprintf("ЖИТ%d", time.Now().UnixNano()+1), RegNumber: reg}
	if id, err := server.preRegistered(ctx, other); err == nil {
		t.Fatalf("a signed-in citizen was matched by register number alone: %s", id)
	}
}

// On a private platform an operator's own e-ID still becomes a platform
// person: it is pre-registration, not a stranger signing up.
func TestAnOperatorsOwnEIDIsProvisionedOnAPrivatePlatform(t *testing.T) {
	server, pool := accessModeServer(t, settings.AccessPrivate)
	t.Setenv("EID_RP_SECRET", "test-linking-key")
	ctx := context.Background()
	identity := &kerneleid.EIDIdentity{CivilID: fmt.Sprintf("ЖИТ%d", time.Now().UnixNano()), RegNumber: testRegNumber(), FirstName: "Оператор", LastName: "Супер"}

	if _, err := server.ProvisionForOperator(ctx, identity); err != nil {
		t.Fatalf("provision: %v", err)
	}
	var userID string
	if err := pool.QueryRow(ctx, `SELECT user_id::text FROM registry.user_eid_identities WHERE user_etsi = $1`,
		kerneleid.UserEtsi(identity.CivilID)).Scan(&userID); err != nil {
		t.Fatalf("the operator is not a verified person: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})
	if _, err := server.ProvisionForOperator(ctx, identity); err != nil {
		t.Fatalf("provisioning twice: %v", err)
	}
}
