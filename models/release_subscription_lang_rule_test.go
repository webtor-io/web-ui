package models

import (
	"context"
	"testing"
)

// TestReleaseSubscriptionLangRuleRoundTrip: migration 78's column starts
// NULL on a new row -- the poller reads that as "recorded before the rule
// existed" -- and MarkReleaseSubscriptionLangRule is what the poller reads
// back on the next run.
func TestReleaseSubscriptionLangRuleRoundTrip(t *testing.T) {
	db := startTestPostgres(t)
	ctx := context.Background()
	lang := "en"
	s := &ReleaseSubscription{
		UserID:            createTestUser(t, db, "rule@example.com"),
		Kind:              ReleaseSubscriptionKindMovie,
		VideoID:           "tt0000001",
		PreferredLanguage: &lang,
	}
	if ok, err := CreateReleaseSubscription(ctx, db, s); err != nil || !ok {
		t.Fatalf("create: ok=%v err=%v", ok, err)
	}
	got := &ReleaseSubscription{ID: s.ID}
	if err := db.Model(got).WherePK().Select(); err != nil {
		t.Fatal(err)
	}
	if got.LangRule != nil {
		t.Fatalf("new row lang_rule %d, want NULL", *got.LangRule)
	}
	if err := MarkReleaseSubscriptionLangRule(ctx, db, s.ID, 2); err != nil {
		t.Fatal(err)
	}
	got = &ReleaseSubscription{ID: s.ID}
	if err := db.Model(got).WherePK().Select(); err != nil {
		t.Fatal(err)
	}
	if got.LangRule == nil || *got.LangRule != 2 {
		t.Fatalf("lang_rule after mark: %v, want 2", got.LangRule)
	}
}
