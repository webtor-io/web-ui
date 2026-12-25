package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
	logtest "github.com/sirupsen/logrus/hooks/test"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/notification"
)

// --- Mock implementations ---

type mockReaperStore struct {
	expiredResources    []vaultModels.Resource
	expiredResourcesErr error
	pledgesWithUsers    map[string][]vaultModels.Pledge
	pledgesWithUsersErr map[string]error
	ghostResources      []vaultModels.Resource
	ghostResourcesErr   error
	userVPs             []vaultModels.UserVP
	userVPsErr          error
	repairErr           error
	repaired            int
	changedResources    map[string]*vaultModels.Resource // as read again; nil: gone
	order               *[]string
}

// step notes what a run did, in order, for the tests that ask.
func step(order *[]string, name string) {
	if order != nil {
		*order = append(*order, name)
	}
}

func (m *mockReaperStore) RepairFunding(_ context.Context) ([]string, error) {
	step(m.order, "repair")
	m.repaired++
	return nil, m.repairErr
}

func (m *mockReaperStore) GetResource(_ context.Context, id string) (*vaultModels.Resource, error) {
	if r, ok := m.changedResources[id]; ok {
		return r, nil
	}
	return &vaultModels.Resource{ResourceID: id}, nil
}

func (m *mockReaperStore) GetUserVPsWithPledges(_ context.Context) ([]vaultModels.UserVP, error) {
	return m.userVPs, m.userVPsErr
}

func (m *mockReaperStore) GetExpiredResources(_ context.Context, _ time.Duration, _ time.Duration, _ time.Duration) ([]vaultModels.Resource, error) {
	step(m.order, "list")
	return m.expiredResources, m.expiredResourcesErr
}

func (m *mockReaperStore) GetGhostResources(_ context.Context) ([]vaultModels.Resource, error) {
	return m.ghostResources, m.ghostResourcesErr
}

func (m *mockReaperStore) GetResourcePledgesWithUsers(_ context.Context, resourceID string) ([]vaultModels.Pledge, error) {
	if m.pledgesWithUsersErr != nil {
		if err, ok := m.pledgesWithUsersErr[resourceID]; ok {
			return nil, err
		}
	}
	if m.pledgesWithUsers != nil {
		return m.pledgesWithUsers[resourceID], nil
	}
	return nil, nil
}

type removePledgeCall struct {
	pledgeID   uuid.UUID
	resourceID string
}

type mockReaperVault struct {
	removePledgeErr    error
	removePledgeCalls  []removePledgeCall
	removeResourceErr  error
	removeResourceIDs  []string
	removePledgeErrMap map[uuid.UUID]error
	updateUserVPIDs    []uuid.UUID
	updateUserVPErr    error
	totals             map[uuid.UUID]*float64 // by user: the balance UpdateUserVP leaves
	settleErr          error
	known              map[uuid.UUID]bool // whom SettleRewards was given
	returned           map[uuid.UUID]bool // by user: RemovePledge gave the reward back
	order              *[]string
}

func (m *mockReaperVault) SettleRewards(_ context.Context, known map[uuid.UUID]bool) (dated, settled int, err error) {
	step(m.order, "settle")
	m.known = known
	return 0, 0, m.settleErr
}

func (m *mockReaperVault) UpdateUserVP(_ context.Context, user *auth.User) (*vaultModels.UserVP, error) {
	step(m.order, "resync")
	m.updateUserVPIDs = append(m.updateUserVPIDs, user.ID)
	return &vaultModels.UserVP{UserID: user.ID, Total: m.totals[user.ID]}, m.updateUserVPErr
}

func (m *mockReaperVault) RemovePledge(_ context.Context, pledge *vaultModels.Pledge) (bool, error) {
	m.removePledgeCalls = append(m.removePledgeCalls, removePledgeCall{
		pledgeID:   pledge.PledgeID,
		resourceID: pledge.ResourceID,
	})
	if m.removePledgeErrMap != nil {
		if err, ok := m.removePledgeErrMap[pledge.PledgeID]; ok {
			return false, err
		}
	}
	return m.returned[pledge.UserID], m.removePledgeErr
}

func (m *mockReaperVault) RemoveResource(_ context.Context, resourceID string) error {
	m.removeResourceIDs = append(m.removeResourceIDs, resourceID)
	return m.removeResourceErr
}

type notificationCall struct {
	email      string
	resourceID string
	action     string
	reward     bool
}

type mockReaperNotification struct {
	sendTransferTimeoutErr error
	sendExpiredErr         error
	calls                  []notificationCall
}

func (m *mockReaperNotification) SendTransferTimeout(to string, _ uuid.UUID, r *vaultModels.Resource, rewardReturned bool) error {
	m.calls = append(m.calls, notificationCall{
		email:      to,
		resourceID: r.ResourceID,
		action:     "transfer_timeout",
		reward:     rewardReturned,
	})
	return m.sendTransferTimeoutErr
}

func (m *mockReaperNotification) SendExpired(to string, _ uuid.UUID, r *vaultModels.Resource) error {
	m.calls = append(m.calls, notificationCall{
		email:      to,
		resourceID: r.ResourceID,
		action:     "expired",
	})
	return m.sendExpiredErr
}

// --- Test helpers ---

func newTestReaper(store reaperStore, v reaperVault, n reaperNotification) *reaper {
	return &reaper{
		store:                 store,
		vault:                 v,
		notification:          n,
		expirePeriod:          7 * 24 * time.Hour,
		abandonedExpirePeriod: 24 * time.Hour,
		transferTimeoutPeriod: 7 * 24 * time.Hour,
	}
}

func makeResource(id string, expiredAt *time.Time) vaultModels.Resource {
	return vaultModels.Resource{
		ResourceID: id,
		RequiredVP: 1.0,
		FundedVP:   1.0,
		Name:       "Test Resource " + id,
		ExpiredAt:  expiredAt,
	}
}

func makePledge(pledgeID uuid.UUID, resourceID string, userID uuid.UUID, amount float64, user *models.User) vaultModels.Pledge {
	return vaultModels.Pledge{
		PledgeID:   pledgeID,
		ResourceID: resourceID,
		UserID:     userID,
		Amount:     amount,
		Funded:     true,
		FrozenAt:   time.Now(),
		User:       user,
	}
}

func timePtr(t time.Time) *time.Time {
	return &t
}

// --- Tests for run ---

func TestRun_NoExpiredResources(t *testing.T) {
	store := &mockReaperStore{expiredResources: []vaultModels.Resource{}}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.run(context.Background())

	if len(v.removeResourceIDs) != 0 {
		t.Errorf("expected no resources removed, got %d", len(v.removeResourceIDs))
	}
}

func TestRun_GetExpiredResourcesError(t *testing.T) {
	store := &mockReaperStore{expiredResourcesErr: fmt.Errorf("db error")}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.run(context.Background())

	if len(v.removeResourceIDs) != 0 {
		t.Errorf("expected no resources removed on error, got %d", len(v.removeResourceIDs))
	}
}

// Nothing is deleted on a count that may be wrong.
func TestRun_RepairFirst(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	for _, repairErr := range []error{nil, errors.New("db error")} {
		store := &mockReaperStore{expiredResources: []vaultModels.Resource{makeResource("res1", expired)}, repairErr: repairErr}
		v := &mockReaperVault{}
		newTestReaper(store, v, &mockReaperNotification{}).run(context.Background())

		want := 1
		if repairErr != nil {
			want = 0
		}
		if store.repaired != 1 || len(v.removeResourceIDs) != want {
			t.Errorf("repair error %v: %d repairs, removed %v; want 1 repair, %d removed", repairErr, store.repaired, v.removeResourceIDs, want)
		}
	}
}

// The rewards are settled on balances just brought in line, and before anything
// is counted or listed, so that the copies they end go with the same run. Whose
// balance is known is what the resync says. A failure costs a trial copy an hour
// more, not the run.
func TestRun_SettlesRewardsBeforeTheList(t *testing.T) {
	for _, settleErr := range []error{nil, errors.New("db error")} {
		id, vp := makeUserVP(vpPtr(250))
		var order []string
		v := &mockReaperVault{settleErr: settleErr, order: &order, totals: map[uuid.UUID]*float64{id: vpPtr(0)}}
		store := &mockReaperStore{userVPs: []vaultModels.UserVP{vp}, order: &order,
			expiredResources: []vaultModels.Resource{makeResource("res1", timePtr(time.Now().Add(-8*24*time.Hour)))}}
		r := newTestReaper(store, v, &mockReaperNotification{})
		r.claims = &mockReaperClaims{points: map[uuid.UUID]*float64{id: vpPtr(0)}}
		r.maxVPDrops = 10
		r.run(context.Background())

		if got := fmt.Sprint(order); got != "[resync settle repair list]" || len(v.removeResourceIDs) != 1 {
			t.Errorf("settle error %v: %s, removed %v", settleErr, got, v.removeResourceIDs)
		}
		if len(v.known) != 1 || !v.known[id] {
			t.Errorf("settle error %v: settled on the balances of %v, want %s", settleErr, v.known, id)
		}
	}
}

// A resource written since the list was read -- a new pledge, a copy that has
// arrived -- keeps its pledges and its copy.
func TestRun_SkipsAResourceThatChanged(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	pledge := func(id string) []vaultModels.Pledge {
		return []vaultModels.Pledge{makePledge(uuid.NewV4(), id, uuid.NewV4(), 1, nil)}
	}
	store := &mockReaperStore{
		expiredResources: []vaultModels.Resource{makeResource("written", expired), makeResource("gone", expired), makeResource("same", expired)},
		ghostResources:   []vaultModels.Resource{makeResource("ghost-written", nil)},
		pledgesWithUsers: map[string][]vaultModels.Pledge{"written": pledge("written"), "gone": pledge("gone"), "same": pledge("same"), "ghost-written": pledge("ghost-written")},
		changedResources: map[string]*vaultModels.Resource{"written": {UpdatedAt: time.Now()}, "gone": nil, "ghost-written": {UpdatedAt: time.Now()}},
	}
	v := &mockReaperVault{}
	newTestReaper(store, v, &mockReaperNotification{}).run(context.Background())

	if len(v.removeResourceIDs) != 1 || v.removeResourceIDs[0] != "same" || len(v.removePledgeCalls) != 1 {
		t.Errorf("removed %v and %d pledges, want only same and its pledge", v.removeResourceIDs, len(v.removePledgeCalls))
	}
}

func TestRun_MultipleResources(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	store := &mockReaperStore{
		expiredResources: []vaultModels.Resource{
			makeResource("res1", expired),
			makeResource("res2", expired),
		},
		pledgesWithUsers: map[string][]vaultModels.Pledge{},
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.run(context.Background())

	if len(v.removeResourceIDs) != 2 {
		t.Errorf("expected 2 resources removed, got %d", len(v.removeResourceIDs))
	}
}

// --- Tests for processResource ---

func TestProcessResource_Expired(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)
	userID := uuid.NewV4()
	pledgeID := uuid.NewV4()

	store := &mockReaperStore{
		pledgesWithUsers: map[string][]vaultModels.Pledge{
			"res1": {
				makePledge(pledgeID, "res1", userID, 1.0, &models.User{
					UserID: userID,
					Email:  "user@example.com",
				}),
			},
		},
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.processResource(context.Background(), resource)

	// Should remove pledge
	if len(v.removePledgeCalls) != 1 {
		t.Fatalf("expected 1 pledge removed, got %d", len(v.removePledgeCalls))
	}
	if v.removePledgeCalls[0].pledgeID != pledgeID {
		t.Errorf("expected pledge ID %s, got %s", pledgeID, v.removePledgeCalls[0].pledgeID)
	}

	// Should send expiration notification (not transfer timeout)
	if len(n.calls) != 1 {
		t.Fatalf("expected 1 notification, got %d", len(n.calls))
	}
	if n.calls[0].action != "expired" {
		t.Errorf("expected 'expired' action, got %q", n.calls[0].action)
	}
	if n.calls[0].email != "user@example.com" {
		t.Errorf("expected email 'user@example.com', got %q", n.calls[0].email)
	}

	// Should remove resource
	if len(v.removeResourceIDs) != 1 {
		t.Fatalf("expected 1 resource removed, got %d", len(v.removeResourceIDs))
	}
	if v.removeResourceIDs[0] != "res1" {
		t.Errorf("expected resource ID 'res1', got %q", v.removeResourceIDs[0])
	}
}

func TestProcessResource_TransferTimeout(t *testing.T) {
	// ExpiredAt == nil indicates transfer timeout
	resource := makeResource("res1", nil)
	userID := uuid.NewV4()
	pledgeID := uuid.NewV4()

	store := &mockReaperStore{
		pledgesWithUsers: map[string][]vaultModels.Pledge{
			"res1": {
				makePledge(pledgeID, "res1", userID, 1.0, &models.User{
					UserID: userID,
					Email:  "user@example.com",
				}),
			},
		},
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.processResource(context.Background(), resource)

	// Should send transfer timeout notification
	if len(n.calls) != 1 {
		t.Fatalf("expected 1 notification, got %d", len(n.calls))
	}
	if n.calls[0].action != "transfer_timeout" {
		t.Errorf("expected 'transfer_timeout' action, got %q", n.calls[0].action)
	}
}

func TestProcessResource_NoPledges(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)

	store := &mockReaperStore{
		pledgesWithUsers: map[string][]vaultModels.Pledge{
			"res1": {},
		},
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.processResource(context.Background(), resource)

	// No pledges to remove
	if len(v.removePledgeCalls) != 0 {
		t.Errorf("expected no pledges removed, got %d", len(v.removePledgeCalls))
	}

	// No notifications
	if len(n.calls) != 0 {
		t.Errorf("expected no notifications, got %d", len(n.calls))
	}

	// Resource should still be removed
	if len(v.removeResourceIDs) != 1 {
		t.Fatalf("expected 1 resource removed, got %d", len(v.removeResourceIDs))
	}
}

func TestProcessResource_GetPledgesError(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)

	store := &mockReaperStore{
		pledgesWithUsersErr: map[string]error{
			"res1": fmt.Errorf("db error"),
		},
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.processResource(context.Background(), resource)

	// Should not remove resource on pledge fetch error
	if len(v.removeResourceIDs) != 0 {
		t.Errorf("expected no resources removed on pledge error, got %d", len(v.removeResourceIDs))
	}
}

func TestProcessResource_RemoveResourceError(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)

	store := &mockReaperStore{
		pledgesWithUsers: map[string][]vaultModels.Pledge{
			"res1": {},
		},
	}
	v := &mockReaperVault{removeResourceErr: fmt.Errorf("api error")}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.processResource(context.Background(), resource)

	// Should attempt to remove resource (it fails but is called)
	if len(v.removeResourceIDs) != 1 {
		t.Errorf("expected 1 remove resource call, got %d", len(v.removeResourceIDs))
	}
}

func TestProcessResource_MultiplePledges(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)
	user1ID := uuid.NewV4()
	user2ID := uuid.NewV4()
	pledge1ID := uuid.NewV4()
	pledge2ID := uuid.NewV4()

	store := &mockReaperStore{
		pledgesWithUsers: map[string][]vaultModels.Pledge{
			"res1": {
				makePledge(pledge1ID, "res1", user1ID, 0.5, &models.User{
					UserID: user1ID,
					Email:  "user1@example.com",
				}),
				makePledge(pledge2ID, "res1", user2ID, 0.5, &models.User{
					UserID: user2ID,
					Email:  "user2@example.com",
				}),
			},
		},
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.processResource(context.Background(), resource)

	if len(v.removePledgeCalls) != 2 {
		t.Fatalf("expected 2 pledges removed, got %d", len(v.removePledgeCalls))
	}
	if len(n.calls) != 2 {
		t.Fatalf("expected 2 notifications, got %d", len(n.calls))
	}

	emails := map[string]bool{}
	for _, call := range n.calls {
		emails[call.email] = true
	}
	if !emails["user1@example.com"] || !emails["user2@example.com"] {
		t.Errorf("expected notifications for both users, got %v", n.calls)
	}
}

// --- Tests for removePledgeAndNotify ---

func TestRemovePledgeAndNotify_Success(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)
	userID := uuid.NewV4()
	pledgeID := uuid.NewV4()
	pledge := makePledge(pledgeID, "res1", userID, 1.0, &models.User{
		UserID: userID,
		Email:  "user@example.com",
	})

	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(nil, v, n)

	r.removePledgeAndNotify(context.Background(), pledge, resource, false)

	if len(v.removePledgeCalls) != 1 {
		t.Fatalf("expected 1 pledge removed, got %d", len(v.removePledgeCalls))
	}
	if len(n.calls) != 1 {
		t.Fatalf("expected 1 notification, got %d", len(n.calls))
	}
	if n.calls[0].action != "expired" {
		t.Errorf("expected 'expired' action, got %q", n.calls[0].action)
	}
}

func TestRemovePledgeAndNotify_TransferTimeout(t *testing.T) {
	resource := makeResource("res1", nil)
	userID := uuid.NewV4()
	pledge := makePledge(uuid.NewV4(), "res1", userID, 1.0, &models.User{
		UserID: userID,
		Email:  "user@example.com",
	})

	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(nil, v, n)

	r.removePledgeAndNotify(context.Background(), pledge, resource, true)

	if len(n.calls) != 1 {
		t.Fatalf("expected 1 notification, got %d", len(n.calls))
	}
	if n.calls[0].action != "transfer_timeout" {
		t.Errorf("expected 'transfer_timeout' action, got %q", n.calls[0].action)
	}
}

func TestRemovePledgeAndNotify_RemovePledgeError(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)
	userID := uuid.NewV4()
	pledge := makePledge(uuid.NewV4(), "res1", userID, 1.0, &models.User{
		UserID: userID,
		Email:  "user@example.com",
	})

	v := &mockReaperVault{removePledgeErr: fmt.Errorf("remove error")}
	n := &mockReaperNotification{}
	r := newTestReaper(nil, v, n)

	r.removePledgeAndNotify(context.Background(), pledge, resource, false)

	// Should not send notification if pledge removal fails
	if len(n.calls) != 0 {
		t.Errorf("expected no notifications on pledge removal error, got %d", len(n.calls))
	}
}

func TestRemovePledgeAndNotify_NilUser(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)
	pledge := makePledge(uuid.NewV4(), "res1", uuid.NewV4(), 1.0, nil)

	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(nil, v, n)

	r.removePledgeAndNotify(context.Background(), pledge, resource, false)

	// Pledge should be removed
	if len(v.removePledgeCalls) != 1 {
		t.Fatalf("expected 1 pledge removed, got %d", len(v.removePledgeCalls))
	}

	// No notification for nil user
	if len(n.calls) != 0 {
		t.Errorf("expected no notifications for nil user, got %d", len(n.calls))
	}
}

// An address nothing can be mailed to is still notified. The reaper is
// destroying something the user spent points on, and Service.Send writes a
// feed entry for exactly this case -- when there is no mailbox, that entry
// IS the notification. An early return here would take the entry with it,
// which is why removePledgeAndNotify carries no deliverability check.
func TestRemovePledgeAndNotify_UndeliverableAddressStillNotified(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)
	userID := uuid.NewV4()
	pledge := makePledge(uuid.NewV4(), "res1", userID, 1.0, &models.User{
		UserID: userID,
		Email:  "admin", // the self-hosted admin sentinel
	})

	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(nil, v, n)

	r.removePledgeAndNotify(context.Background(), pledge, resource, false)

	// Pledge should be removed
	if len(v.removePledgeCalls) != 1 {
		t.Fatalf("expected 1 pledge removed, got %d", len(v.removePledgeCalls))
	}

	if len(n.calls) != 1 {
		t.Fatalf("expected 1 notification for the undeliverable address, got %d", len(n.calls))
	}
	if n.calls[0].email != "admin" {
		t.Errorf("notification address: got %q, want the account's own %q", n.calls[0].email, "admin")
	}
}

// The same for an account with no address at all. public."user" declares
// email NOT NULL, so this is a shape fixtures produce rather than one
// production does -- but the rule is identical, and the old guard treated
// the two cases together, so both are pinned.
func TestRemovePledgeAndNotify_EmptyEmailStillNotified(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)
	userID := uuid.NewV4()
	pledge := makePledge(uuid.NewV4(), "res1", userID, 1.0, &models.User{
		UserID: userID,
		Email:  "",
	})

	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(nil, v, n)

	r.removePledgeAndNotify(context.Background(), pledge, resource, false)

	if len(v.removePledgeCalls) != 1 {
		t.Fatalf("expected 1 pledge removed, got %d", len(v.removePledgeCalls))
	}
	if len(n.calls) != 1 {
		t.Fatalf("expected 1 notification for the addressless account, got %d", len(n.calls))
	}
}

// The same claim as TestRemovePledgeAndNotify_UndeliverableAddressStillNotified,
// made against the real notification.Service over a real journal instead of
// a recording mock. The mock proves only that sendNotification was reached;
// what has to hold is that a row lands in the user's feed, and that is
// Service.Send's decision, not the reaper's.
func TestRemovePledgeAndNotify_UndeliverableAddressReachesTheFeed(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)
	userID := uuid.NewV4()
	pledge := makePledge(uuid.NewV4(), "res1", userID, 1.0, &models.User{
		UserID: userID,
		Email:  "admin",
	})

	mail := &recordingMailer{}
	ns := notification.NewWith(&memJournal{}, mail, nil, "https://webtor.io", "templates/notification")

	v := &mockReaperVault{}
	r := newTestReaper(nil, v, ns)

	r.removePledgeAndNotify(context.Background(), pledge, resource, false)

	rows, err := ns.ListByUser(context.Background(), userID, 10)
	if err != nil {
		t.Fatalf("list notifications: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("feed rows: got %d, want 1 — the entry IS the notification when there is no mailbox", len(rows))
	}
	if rows[0].Key != "expired-res1" {
		t.Errorf("feed row key: got %q, want %q", rows[0].Key, "expired-res1")
	}
	if rows[0].UserID == nil || *rows[0].UserID != userID {
		t.Errorf("feed row is not attributed to the user: %v", rows[0].UserID)
	}
	if rows[0].To != nil {
		t.Errorf("feed row carries To=%q; an undeliverable address must not be recorded as a destination", *rows[0].To)
	}
	if len(mail.sent) != 0 {
		t.Errorf("letters sent: got %d, want 0 — there is no address to send to", len(mail.sent))
	}
}

// --- Tests for sendNotification ---

func TestSendNotification_Expired(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)

	n := &mockReaperNotification{}
	r := newTestReaper(nil, nil, n)

	r.sendNotification("user@example.com", uuid.NewV4(), resource, false, false)

	if len(n.calls) != 1 {
		t.Fatalf("expected 1 notification, got %d", len(n.calls))
	}
	if n.calls[0].action != "expired" {
		t.Errorf("expected 'expired' action, got %q", n.calls[0].action)
	}
	if n.calls[0].email != "user@example.com" {
		t.Errorf("expected email 'user@example.com', got %q", n.calls[0].email)
	}
	if n.calls[0].resourceID != "res1" {
		t.Errorf("expected resource ID 'res1', got %q", n.calls[0].resourceID)
	}
}

func TestSendNotification_TransferTimeout(t *testing.T) {
	resource := makeResource("res1", nil)

	n := &mockReaperNotification{}
	r := newTestReaper(nil, nil, n)

	r.sendNotification("user@example.com", uuid.NewV4(), resource, true, false)

	if len(n.calls) != 1 {
		t.Fatalf("expected 1 notification, got %d", len(n.calls))
	}
	if n.calls[0].action != "transfer_timeout" {
		t.Errorf("expected 'transfer_timeout' action, got %q", n.calls[0].action)
	}
}

func TestSendNotification_ExpiredError(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)

	n := &mockReaperNotification{sendExpiredErr: fmt.Errorf("mail error")}
	r := newTestReaper(nil, nil, n)

	// Should not panic, just log the error
	r.sendNotification("user@example.com", uuid.NewV4(), resource, false, false)

	if len(n.calls) != 1 {
		t.Fatalf("expected 1 notification attempt, got %d", len(n.calls))
	}
}

func TestSendNotification_TransferTimeoutError(t *testing.T) {
	resource := makeResource("res1", nil)

	n := &mockReaperNotification{sendTransferTimeoutErr: fmt.Errorf("mail error")}
	r := newTestReaper(nil, nil, n)

	// Should not panic, just log the error
	r.sendNotification("user@example.com", uuid.NewV4(), resource, true, false)

	if len(n.calls) != 1 {
		t.Fatalf("expected 1 notification attempt, got %d", len(n.calls))
	}
}

// --- Tests for full reap flow ---

func TestRun_FullFlow_MixedResources(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	user1ID := uuid.NewV4()
	user2ID := uuid.NewV4()
	pledge1ID := uuid.NewV4()
	pledge2ID := uuid.NewV4()

	store := &mockReaperStore{
		expiredResources: []vaultModels.Resource{
			makeResource("expired-res", expired), // has ExpiredAt -> expiration
			makeResource("timeout-res", nil),     // no ExpiredAt -> transfer timeout
		},
		pledgesWithUsers: map[string][]vaultModels.Pledge{
			"expired-res": {
				makePledge(pledge1ID, "expired-res", user1ID, 1.0, &models.User{
					UserID: user1ID,
					Email:  "user1@example.com",
				}),
			},
			"timeout-res": {
				makePledge(pledge2ID, "timeout-res", user2ID, 2.0, &models.User{
					UserID: user2ID,
					Email:  "user2@example.com",
				}),
			},
		},
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.run(context.Background())

	// Both pledges should be removed
	if len(v.removePledgeCalls) != 2 {
		t.Fatalf("expected 2 pledges removed, got %d", len(v.removePledgeCalls))
	}

	// Both resources should be removed
	if len(v.removeResourceIDs) != 2 {
		t.Fatalf("expected 2 resources removed, got %d", len(v.removeResourceIDs))
	}

	// Should have 2 notifications with correct types
	if len(n.calls) != 2 {
		t.Fatalf("expected 2 notifications, got %d", len(n.calls))
	}

	notificationTypes := map[string]string{}
	for _, call := range n.calls {
		notificationTypes[call.email] = call.action
	}

	if notificationTypes["user1@example.com"] != "expired" {
		t.Errorf("expected 'expired' for user1, got %q", notificationTypes["user1@example.com"])
	}
	if notificationTypes["user2@example.com"] != "transfer_timeout" {
		t.Errorf("expected 'transfer_timeout' for user2, got %q", notificationTypes["user2@example.com"])
	}
}

func TestRun_PartialPledgeRemovalFailure(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	user1ID := uuid.NewV4()
	user2ID := uuid.NewV4()
	pledge1ID := uuid.NewV4()
	pledge2ID := uuid.NewV4()

	store := &mockReaperStore{
		expiredResources: []vaultModels.Resource{
			makeResource("res1", expired),
		},
		pledgesWithUsers: map[string][]vaultModels.Pledge{
			"res1": {
				makePledge(pledge1ID, "res1", user1ID, 0.5, &models.User{
					UserID: user1ID,
					Email:  "user1@example.com",
				}),
				makePledge(pledge2ID, "res1", user2ID, 0.5, &models.User{
					UserID: user2ID,
					Email:  "user2@example.com",
				}),
			},
		},
	}
	v := &mockReaperVault{
		removePledgeErrMap: map[uuid.UUID]error{
			pledge1ID: fmt.Errorf("remove error for pledge1"),
		},
	}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.run(context.Background())

	// Both pledge removals attempted
	if len(v.removePledgeCalls) != 2 {
		t.Fatalf("expected 2 pledge removal attempts, got %d", len(v.removePledgeCalls))
	}

	// Only one notification (pledge2 succeeded, pledge1 failed)
	if len(n.calls) != 1 {
		t.Fatalf("expected 1 notification (only successful pledge), got %d", len(n.calls))
	}
	if n.calls[0].email != "user2@example.com" {
		t.Errorf("expected notification for user2, got %q", n.calls[0].email)
	}

	// Resource should still be removed
	if len(v.removeResourceIDs) != 1 {
		t.Errorf("expected resource to still be removed, got %d removals", len(v.removeResourceIDs))
	}
}

// Two pledgers, one mailable and one not: both are notified. The
// unmailable one gets a feed entry rather than a letter, which is the point
// -- an instance whose only account is the self-hosted admin would
// otherwise lose every resource in silence.
func TestProcessResource_PledgeWithUndeliverableAddress_And_PledgeWithEmail(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	resource := makeResource("res1", expired)
	user1ID := uuid.NewV4()
	user2ID := uuid.NewV4()

	store := &mockReaperStore{
		pledgesWithUsers: map[string][]vaultModels.Pledge{
			"res1": {
				makePledge(uuid.NewV4(), "res1", user1ID, 0.5, &models.User{
					UserID: user1ID,
					Email:  "admin", // nothing can be mailed here
				}),
				makePledge(uuid.NewV4(), "res1", user2ID, 0.5, &models.User{
					UserID: user2ID,
					Email:  "user2@example.com",
				}),
			},
		},
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.processResource(context.Background(), resource)

	// Both pledges should be removed
	if len(v.removePledgeCalls) != 2 {
		t.Fatalf("expected 2 pledges removed, got %d", len(v.removePledgeCalls))
	}

	if len(n.calls) != 2 {
		t.Fatalf("expected 2 notifications, got %d — both pledgers are owed one", len(n.calls))
	}
	got := map[string]bool{}
	for _, c := range n.calls {
		got[c.email] = true
	}
	if !got["admin"] || !got["user2@example.com"] {
		t.Errorf("notified addresses: %v, want both admin and user2@example.com", got)
	}
}

// --- Tests for ghost resource reaping ---

func TestReapGhostResources_NoGhosts(t *testing.T) {
	store := &mockReaperStore{
		expiredResources: []vaultModels.Resource{},
		ghostResources:   []vaultModels.Resource{},
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.run(context.Background())

	if len(v.removeResourceIDs) != 0 {
		t.Errorf("expected no resources removed, got %d", len(v.removeResourceIDs))
	}
}

func TestReapGhostResources_RemovesGhosts(t *testing.T) {
	store := &mockReaperStore{
		expiredResources: []vaultModels.Resource{},
		ghostResources: []vaultModels.Resource{
			{ResourceID: "ghost1", Name: "Ghost Resource 1", FundedVP: 10.0, RequiredVP: 10.0, Funded: true, Vaulted: true},
			{ResourceID: "ghost2", Name: "Ghost Resource 2", FundedVP: 5.0, RequiredVP: 5.0, Funded: true, Vaulted: true},
		},
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.run(context.Background())

	if len(v.removeResourceIDs) != 2 {
		t.Fatalf("expected 2 ghost resources removed, got %d", len(v.removeResourceIDs))
	}
	if v.removeResourceIDs[0] != "ghost1" || v.removeResourceIDs[1] != "ghost2" {
		t.Errorf("expected ghost1 and ghost2 removed, got %v", v.removeResourceIDs)
	}
	// No pledge removals or notifications for ghost resources
	if len(v.removePledgeCalls) != 0 {
		t.Errorf("expected no pledge removals for ghosts, got %d", len(v.removePledgeCalls))
	}
	if len(n.calls) != 0 {
		t.Errorf("expected no notifications for ghosts, got %d", len(n.calls))
	}
}

func TestReapGhostResources_GetError(t *testing.T) {
	store := &mockReaperStore{
		expiredResources:  []vaultModels.Resource{},
		ghostResourcesErr: fmt.Errorf("db error"),
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.run(context.Background())

	if len(v.removeResourceIDs) != 0 {
		t.Errorf("expected no resources removed on error, got %d", len(v.removeResourceIDs))
	}
}

func TestReapGhostResources_PartialRemoveError(t *testing.T) {
	store := &mockReaperStore{
		expiredResources: []vaultModels.Resource{},
		ghostResources: []vaultModels.Resource{
			{ResourceID: "ghost1", Name: "Ghost 1", FundedVP: 10.0},
			{ResourceID: "ghost2", Name: "Ghost 2", FundedVP: 5.0},
		},
	}
	// RemoveResource always fails
	v := &mockReaperVault{removeResourceErr: fmt.Errorf("api error")}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.run(context.Background())

	// Both removals attempted despite errors
	if len(v.removeResourceIDs) != 2 {
		t.Errorf("expected 2 removal attempts, got %d", len(v.removeResourceIDs))
	}
}

func TestReapGhostResources_MixedWithExpired(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	userID := uuid.NewV4()

	store := &mockReaperStore{
		expiredResources: []vaultModels.Resource{
			makeResource("expired-res", expired),
		},
		pledgesWithUsers: map[string][]vaultModels.Pledge{
			"expired-res": {
				makePledge(uuid.NewV4(), "expired-res", userID, 1.0, &models.User{
					UserID: userID,
					Email:  "user@example.com",
				}),
			},
		},
		ghostResources: []vaultModels.Resource{
			{ResourceID: "ghost1", Name: "Ghost 1", FundedVP: 10.0},
		},
	}
	v := &mockReaperVault{}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.run(context.Background())

	// 1 expired + 1 ghost = 2 resources removed
	if len(v.removeResourceIDs) != 2 {
		t.Fatalf("expected 2 resources removed, got %d", len(v.removeResourceIDs))
	}
	if v.removeResourceIDs[0] != "expired-res" {
		t.Errorf("expected expired-res first, got %q", v.removeResourceIDs[0])
	}
	if v.removeResourceIDs[1] != "ghost1" {
		t.Errorf("expected ghost1 second, got %q", v.removeResourceIDs[1])
	}
	// 1 pledge removal (from expired), 1 notification
	if len(v.removePledgeCalls) != 1 {
		t.Errorf("expected 1 pledge removal, got %d", len(v.removePledgeCalls))
	}
	if len(n.calls) != 1 {
		t.Errorf("expected 1 notification, got %d", len(n.calls))
	}
}

// fkReaperVault refuses to remove a resource that still has pledges, the way
// pledge_resource_fk (ON DELETE RESTRICT) does.
type fkReaperVault struct {
	mockReaperVault
	pledges map[string]int
}

func (m *fkReaperVault) RemovePledge(ctx context.Context, pledge *vaultModels.Pledge) (bool, error) {
	m.pledges[pledge.ResourceID]--
	return m.mockReaperVault.RemovePledge(ctx, pledge)
}

func (m *fkReaperVault) RemoveResource(ctx context.Context, resourceID string) error {
	if m.pledges[resourceID] > 0 {
		return fmt.Errorf("violates foreign key constraint pledge_resource_fk")
	}
	return m.mockReaperVault.RemoveResource(ctx, resourceID)
}

// A ghost with an UNFUNDED pledge left on it: the pledger lost their points,
// the pledge row stayed. Removing the resource alone deleted the content from
// the Vault and then failed on the foreign key -- hourly, for three weeks
// (a1ad8f2e, 2026-08-29..09-21), leaving a row that said "vaulted".
func TestReapGhostResources_WithLeftoverPledge(t *testing.T) {
	userID := uuid.NewV4()
	pledgeID := uuid.NewV4()
	store := &mockReaperStore{
		ghostResources: []vaultModels.Resource{makeResource("ghost", nil)},
		pledgesWithUsers: map[string][]vaultModels.Pledge{
			"ghost": {makePledge(pledgeID, "ghost", userID, 25.8, &models.User{UserID: userID, Email: "user@example.com"})},
		},
	}
	v := &fkReaperVault{pledges: map[string]int{"ghost": 1}}
	n := &mockReaperNotification{}
	r := newTestReaper(store, v, n)

	r.reapGhostResources(context.Background())

	if len(v.removePledgeCalls) != 1 || v.removePledgeCalls[0].pledgeID != pledgeID {
		t.Fatalf("the leftover pledge was not removed: %+v", v.removePledgeCalls)
	}
	if len(v.removeResourceIDs) != 1 || v.removeResourceIDs[0] != "ghost" {
		t.Fatalf("the ghost was not removed: %v", v.removeResourceIDs)
	}
	// The content was stored and lost its funding: "expired", not "we could
	// not store it" -- although ExpiredAt is nil, which is what processResource
	// reads as a transfer timeout.
	if len(n.calls) != 1 || n.calls[0].action != "expired" {
		t.Fatalf("notification: %+v", n.calls)
	}
}

// Only the letter that a transfer failed speaks of the trial copy, and never that
// of the other pledger on the same resource. "Available again" has to be true:
// the account is free and its tier still gives a trial copy. What cannot be read
// makes it the ordinary letter. The claims are asked only about an account whose
// reward went back.
func TestReapResource_RewardLetters(t *testing.T) {
	expired := timePtr(time.Now().Add(-8 * 24 * time.Hour))
	for _, c := range []struct {
		name      string
		expiredAt *time.Time
		returned  bool
		paid      bool
		noTerms   bool
		claimsErr error
		want      bool
	}{
		{name: "timed out, returned", returned: true, want: true},
		{name: "timed out, spent before"},
		{name: "timed out, not offered any more", returned: true, noTerms: true},
		{name: "timed out, on a paid plan", returned: true, paid: true},
		{name: "timed out, claims unread", returned: true, claimsErr: errors.New("boom")},
		{name: "expired", expiredAt: expired, returned: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			mine, other := uuid.NewV4(), uuid.NewV4()
			const res = "res1"
			store := &mockReaperStore{pledgesWithUsers: map[string][]vaultModels.Pledge{res: {
				makePledge(uuid.NewV4(), res, mine, 1, &models.User{UserID: mine, Email: "mine@example.com"}),
				makePledge(uuid.NewV4(), res, other, 1, &models.User{UserID: other, Email: "other@example.com"}),
			}}}
			n := &mockReaperNotification{}
			cl := &mockReaperClaims{paid: map[uuid.UUID]bool{mine: c.paid}, noTerms: c.noTerms, errs: map[uuid.UUID]error{mine: c.claimsErr}}
			r := newTestReaper(store, &mockReaperVault{returned: map[uuid.UUID]bool{mine: c.returned}}, n)
			r.claims = cl
			r.processResource(context.Background(), makeResource(res, c.expiredAt))

			got := map[string]bool{}
			for _, call := range n.calls {
				got[call.email] = call.reward
			}
			if len(n.calls) != 2 || got["mine@example.com"] != c.want || got["other@example.com"] {
				t.Errorf("letters %+v; want mine %v, the other's ordinary", n.calls, c.want)
			}
			for _, id := range cl.asked {
				if id != mine {
					t.Error("the claims were asked about the account without a reward")
				}
			}
		})
	}
}

// The case the ghost sweep was written for: the user is gone, the pledges went
// with them.
func TestReapGhostResources_NoPledges(t *testing.T) {
	store := &mockReaperStore{ghostResources: []vaultModels.Resource{makeResource("ghost", nil)}}
	v := &fkReaperVault{pledges: map[string]int{}}
	n := &mockReaperNotification{}
	newTestReaper(store, v, n).reapGhostResources(context.Background())
	if len(v.removeResourceIDs) != 1 || len(n.calls) != 0 {
		t.Fatalf("removed %v, notified %+v", v.removeResourceIDs, n.calls)
	}
}

// --- Tests for resyncUserVP ---

type mockReaperClaims struct {
	points  map[uuid.UUID]*float64
	errs    map[uuid.UUID]error
	paid    map[uuid.UUID]bool
	noTerms bool        // no tier gives a trial copy
	asked   []uuid.UUID // whom VaultTry was asked about
}

func (m *mockReaperClaims) VaultTry(user *auth.User) (bool, error) {
	m.asked = append(m.asked, user.ID)
	return !m.paid[user.ID] && !m.noTerms, m.errs[user.ID]
}

func (m *mockReaperClaims) Points(user *auth.User) (*float64, error) {
	if err, ok := m.errs[user.ID]; ok {
		return nil, err
	}
	return m.points[user.ID], nil
}

func vpPtr(v float64) *float64 { return &v }

func makeUserVP(total *float64) (uuid.UUID, vaultModels.UserVP) {
	id := uuid.NewV4()
	return id, vaultModels.UserVP{UserID: id, Total: total, User: &models.User{UserID: id, Email: id.String() + "@example.com"}}
}

func newResyncReaper(vps []vaultModels.UserVP, cl *mockReaperClaims, maxDrops int) (*reaper, *mockReaperVault) {
	v := &mockReaperVault{}
	r := newTestReaper(&mockReaperStore{userVPs: vps}, v, &mockReaperNotification{})
	r.claims = cl
	r.maxVPDrops = maxDrops
	return r, v
}

func TestResyncUserVP_UpdatesOnlyChangedBalances(t *testing.T) {
	lapsed, lapsedVP := makeUserVP(vpPtr(50))
	paying, payingVP := makeUserVP(vpPtr(250))
	upgraded, upgradedVP := makeUserVP(vpPtr(50))
	cl := &mockReaperClaims{points: map[uuid.UUID]*float64{
		lapsed:   vpPtr(0),
		paying:   vpPtr(250),
		upgraded: vpPtr(1000),
	}}
	r, v := newResyncReaper([]vaultModels.UserVP{lapsedVP, payingVP, upgradedVP}, cl, 10)

	r.resyncUserVP(context.Background())

	if len(v.updateUserVPIDs) != 2 || v.updateUserVPIDs[0] != lapsed || v.updateUserVPIDs[1] != upgraded {
		t.Fatalf("expected updates for lapsed and upgraded only, got %v", v.updateUserVPIDs)
	}
}

func TestResyncUserVP_TooManyDropsChangesNothing(t *testing.T) {
	var vps []vaultModels.UserVP
	cl := &mockReaperClaims{points: map[uuid.UUID]*float64{}}
	for i := 0; i < 3; i++ {
		id, vp := makeUserVP(vpPtr(250))
		vps = append(vps, vp)
		cl.points[id] = vpPtr(0)
	}
	r, v := newResyncReaper(vps, cl, 2)

	r.resyncUserVP(context.Background())

	if len(v.updateUserVPIDs) != 0 {
		t.Fatalf("expected no updates over the drop limit, got %d", len(v.updateUserVPIDs))
	}
}

func TestResyncUserVP_DropsAtTheLimitApply(t *testing.T) {
	var vps []vaultModels.UserVP
	cl := &mockReaperClaims{points: map[uuid.UUID]*float64{}}
	for i := 0; i < 2; i++ {
		id, vp := makeUserVP(vpPtr(250))
		vps = append(vps, vp)
		cl.points[id] = vpPtr(0)
	}
	r, v := newResyncReaper(vps, cl, 2)

	r.resyncUserVP(context.Background())

	if len(v.updateUserVPIDs) != 2 {
		t.Fatalf("expected 2 updates at the limit, got %d", len(v.updateUserVPIDs))
	}
}

func TestResyncUserVP_RaisesDoNotCountAsDrops(t *testing.T) {
	var vps []vaultModels.UserVP
	cl := &mockReaperClaims{points: map[uuid.UUID]*float64{}}
	for i := 0; i < 3; i++ {
		id, vp := makeUserVP(vpPtr(50))
		vps = append(vps, vp)
		cl.points[id] = vpPtr(250)
	}
	r, v := newResyncReaper(vps, cl, 0)

	r.resyncUserVP(context.Background())

	if len(v.updateUserVPIDs) != 3 {
		t.Fatalf("expected raises to apply with a zero drop limit, got %d", len(v.updateUserVPIDs))
	}
}

func TestResyncUserVP_UnlimitedToFiniteIsADrop(t *testing.T) {
	id, vp := makeUserVP(nil)
	cl := &mockReaperClaims{points: map[uuid.UUID]*float64{id: vpPtr(1000)}}
	r, v := newResyncReaper([]vaultModels.UserVP{vp}, cl, 0)

	r.resyncUserVP(context.Background())

	if len(v.updateUserVPIDs) != 0 {
		t.Fatalf("expected unlimited -> 1000 to count as a drop, got %d updates", len(v.updateUserVPIDs))
	}
}

func TestResyncUserVP_ClaimsErrorSkipsUser(t *testing.T) {
	failing, failingVP := makeUserVP(vpPtr(250))
	lapsed, lapsedVP := makeUserVP(vpPtr(250))
	cl := &mockReaperClaims{
		points: map[uuid.UUID]*float64{lapsed: vpPtr(0)},
		errs:   map[uuid.UUID]error{failing: fmt.Errorf("claims unavailable")},
	}
	r, v := newResyncReaper([]vaultModels.UserVP{failingVP, lapsedVP}, cl, 10)

	r.resyncUserVP(context.Background())

	if len(v.updateUserVPIDs) != 1 || v.updateUserVPIDs[0] != lapsed {
		t.Fatalf("expected only the lapsed user updated, got %v", v.updateUserVPIDs)
	}
}

func TestRun_ResyncBeforeReap(t *testing.T) {
	id, vp := makeUserVP(vpPtr(250))
	cl := &mockReaperClaims{points: map[uuid.UUID]*float64{id: vpPtr(0)}}
	r, v := newResyncReaper([]vaultModels.UserVP{vp}, cl, 10)

	r.run(context.Background())

	if len(v.updateUserVPIDs) != 1 {
		t.Fatalf("expected run to resync balances, got %d updates", len(v.updateUserVPIDs))
	}
}

// claimsAnswer makes f grant points to a silver account, the pass unread or
// not.
func claimsAnswer(f *claimstest.Fake, points uint64, unknown bool) {
	f.Set(func(*proto.GetRequest) *proto.GetResponse {
		return &proto.GetResponse{
			Context: &proto.Context{Tier: &proto.Tier{Name: "silver"}, Pass: &proto.Pass{Unknown: unknown}},
			Claims:  &proto.Claims{Vault: &proto.Vault{Points: &points}},
		}
	})
}

// An answer whose pass could not be read is no answer for the resync: its
// points may be the gift's absence, not the user's.
func TestClaimsPointsRefusesAnUnreadPass(t *testing.T) {
	f := &claimstest.Fake{}
	cp := &claimsPoints{cl: claimstest.Serve(t, f, &cs.PG{})}

	claimsAnswer(f, 0, true)
	if p, err := cp.Points(&auth.User{Email: "a@example.com"}); !errors.Is(err, errPassUnknown) {
		t.Errorf("unread pass: Points %v, %v; want errPassUnknown", p, err)
	}

	claimsAnswer(f, 250, false)
	if p, err := cp.Points(&auth.User{Email: "b@example.com"}); err != nil || p == nil || *p != 250 {
		t.Errorf("read pass: Points %v, %v; want 250", p, err)
	}
}

// A free copy can be taken again by a free account whose tier gives one.
func TestClaimsVaultTry(t *testing.T) {
	f := &claimstest.Fake{}
	cp := &claimsPoints{cl: claimstest.Serve(t, f, &cs.PG{})}
	vaultTry, film := &proto.Trial{Kind: proto.TrialKind_TRIAL_KIND_VAULT, Resources: 1, Days: 3}, &proto.Trial{Kind: proto.TrialKind_TRIAL_KIND_FILM, Resources: 1, Days: 3}
	onPlan := claimstest.Free(vaultTry)
	onPlan.Context.Tier = &proto.Tier{Id: 2, Name: "silver"}
	unread := claimstest.Free(vaultTry)
	unread.Context.Pass = &proto.Pass{Unknown: true}
	for name, c := range map[string]struct {
		d    *claims.Data
		want bool
		err  error
	}{
		"free":          {d: claimstest.Free(film, vaultTry), want: true},
		"no terms":      {d: claimstest.Free()},
		"another kind":  {d: claimstest.Free(film)},
		"on a plan":     {d: onPlan},
		"pass not read": {d: unread, err: errPassUnknown},
	} {
		f.Set(func(*proto.GetRequest) *proto.GetResponse { return c.d })
		if got, err := cp.VaultTry(&auth.User{Email: name + "@example.com"}); got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: %v, %v; want %v, %v", name, got, err, c.want, c.err)
		}
	}
}

// A letter's account is looked up by its email and its Patreon together: a plan
// that hangs on either leaves it no trial copy.
func TestReaperVaultTryAsksByEmailAndPatreon(t *testing.T) {
	const email = "a@example.com"
	patreon := "42"
	f := &claimstest.Fake{}
	f.Set(func(q *proto.GetRequest) *proto.GetResponse {
		d := claimstest.Free(&proto.Trial{Kind: proto.TrialKind_TRIAL_KIND_VAULT, Resources: 1, Days: 3})
		if q.Email == email && q.PatreonUserId == patreon {
			d.Context.Tier = &proto.Tier{Id: 2, Name: "silver"}
		}
		return d
	})
	r := &reaper{claims: &claimsPoints{cl: claimstest.Serve(t, f, &cs.PG{})}}
	if r.vaultTry(&models.User{Email: email, PatreonUserID: &patreon}) {
		t.Error("a paying account can take a trial copy")
	}
	if !r.vaultTry(&models.User{Email: "b@example.com"}) {
		t.Error("a free account cannot")
	}
}

// Whose balance is known: it is what this run's claims give, already or after the
// update. A claims error, an unread pass, a failed update and a balance the
// update left as it was are not known, and nobody's is when the claims look
// broken or the accounts could not be read: a trial copy is deleted on it.
func TestResyncUserVP_KnownBalances(t *testing.T) {
	ids, vps := map[string]uuid.UUID{}, []vaultModels.UserVP{}
	points, errs := map[uuid.UUID]*float64{}, map[uuid.UUID]error{}
	add := func(name string, total, claimed *float64, err error) {
		id, vp := makeUserVP(total)
		ids[name], vps, points[id] = id, append(vps, vp), claimed
		if err != nil {
			errs[id] = err
		}
	}
	add("same", vpPtr(0), vpPtr(0), nil)
	add("unlimited", nil, nil, nil)
	add("raised", vpPtr(0), vpPtr(250), nil)
	add("kept as it was", vpPtr(250), vpPtr(0), nil)
	add("claims failed", vpPtr(0), nil, errors.New("claims unavailable"))
	add("pass unread", vpPtr(0), nil, errPassUnknown)
	vps = append(vps, vaultModels.UserVP{UserID: uuid.NewV4(), Total: vpPtr(0)}) // no user row

	r, v := newResyncReaper(vps, &mockReaperClaims{points: points, errs: errs}, 1)
	v.totals = map[uuid.UUID]*float64{ids["raised"]: vpPtr(250), ids["kept as it was"]: vpPtr(250)}
	want := map[uuid.UUID]bool{ids["same"]: true, ids["unlimited"]: true, ids["raised"]: true}
	if got := r.resyncUserVP(context.Background()); !reflect.DeepEqual(got, want) {
		t.Errorf("known %v, want %v of %v", got, want, ids)
	}

	v.updateUserVPErr = errors.New("no database")
	delete(want, ids["raised"])
	if got := r.resyncUserVP(context.Background()); !reflect.DeepEqual(got, want) {
		t.Errorf("the update fails: known %v, want %v of %v", got, want, ids)
	}

	r.maxVPDrops = 0
	if got := r.resyncUserVP(context.Background()); got != nil {
		t.Errorf("too many drops: known %v, want none", got)
	}
	r.store = &mockReaperStore{userVPsErr: errors.New("no database")}
	if got := r.resyncUserVP(context.Background()); got != nil {
		t.Errorf("the accounts unread: known %v, want none", got)
	}
}

// Every user Points fails for is counted in skipped. An unread pass hits
// every pledger at once, so it gets no line per user: skipped says it.
func TestResyncUserVP_CountsSkipped(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()
	unread, unreadVP := makeUserVP(vpPtr(250))
	failing, failingVP := makeUserVP(vpPtr(250))
	lapsed, lapsedVP := makeUserVP(vpPtr(250))
	cl := &mockReaperClaims{
		points: map[uuid.UUID]*float64{lapsed: vpPtr(0)},
		errs:   map[uuid.UUID]error{unread: errPassUnknown, failing: fmt.Errorf("claims unavailable")},
	}
	r, _ := newResyncReaper([]vaultModels.UserVP{unreadVP, failingVP, lapsedVP}, cl, 10)

	r.resyncUserVP(context.Background())

	done, warns := 0, 0
	for _, e := range hook.AllEntries() {
		switch e.Message {
		case "balance resync done":
			done++
			if e.Data["skipped"] != 2 || e.Data["changed"] != 1 {
				t.Errorf("balance resync done: %v; want skipped 2, changed 1", e.Data)
			}
		case "failed to get claims for balance resync, skipping user":
			warns++
			if e.Data["user_id"] != failing {
				t.Errorf("skip warning for %v; want only %v", e.Data["user_id"], failing)
			}
		}
		if e.Data["user_id"] == unread {
			t.Errorf("a line for the unread pass's user: %q", e.Message)
		}
	}
	if done != 1 || warns != 1 {
		t.Errorf("%d balance resync done, %d skip warnings; want 1 and 1", done, warns)
	}
}
