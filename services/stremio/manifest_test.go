package stremio

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
)

func TestNewManifest(t *testing.T) {
	domain := "https://test.example.com"

	manifest := NewManifest(domain, nil, false)

	if manifest == nil {
		t.Fatal("NewManifest returned nil")
	}

	if manifest.domain != domain {
		t.Errorf("Expected domain '%s', got '%s'", domain, manifest.domain)
	}
}

func TestManifest_GetManifest(t *testing.T) {
	domain := "https://webtor.io"
	manifest := NewManifest(domain, nil, false)

	ctx := context.Background()
	response, err := manifest.GetManifest(ctx)

	if err != nil {
		t.Fatalf("GetManifest failed: %v", err)
	}

	if response == nil {
		t.Fatal("GetManifest returned nil response")
	}

	// Test manifest fields
	if response.Id != "org.stremio.webtor.io" {
		t.Errorf("Expected ID 'org.stremio.webtor.io', got '%s'", response.Id)
	}

	if response.Version != "0.1.0" {
		t.Errorf("Expected Version '0.1.0', got '%s'", response.Version)
	}

	if response.Name != "Webtor.io" {
		t.Errorf("Expected Name 'Webtor.io', got '%s'", response.Name)
	}

	if response.Description != manifestDescription {
		t.Errorf("Description = %q, want %q", response.Description, manifestDescription)
	}

	// Test types
	expectedTypes := []string{"movie", "series"}
	if len(response.Types) != len(expectedTypes) {
		t.Errorf("Expected %d types, got %d", len(expectedTypes), len(response.Types))
	}
	for i, expectedType := range expectedTypes {
		if i >= len(response.Types) || response.Types[i] != expectedType {
			t.Errorf("Expected type[%d] '%s', got '%s'", i, expectedType, response.Types[i])
		}
	}

	// Test catalogs
	expectedCatalogs := []CatalogItem{
		{"movie", catalogID},
		{"series", catalogID},
	}
	if len(response.Catalogs) != len(expectedCatalogs) {
		t.Errorf("Expected %d catalogs, got %d", len(expectedCatalogs), len(response.Catalogs))
	}
	for i, expectedCatalog := range expectedCatalogs {
		if i >= len(response.Catalogs) {
			t.Errorf("Missing catalog at index %d", i)
			continue
		}
		if response.Catalogs[i].Type != expectedCatalog.Type {
			t.Errorf("Expected catalog[%d].Type '%s', got '%s'", i, expectedCatalog.Type, response.Catalogs[i].Type)
		}
		if response.Catalogs[i].Id != expectedCatalog.Id {
			t.Errorf("Expected catalog[%d].Id '%s', got '%s'", i, expectedCatalog.Id, response.Catalogs[i].Id)
		}
	}

	// Test resources (Resources is interface{} but should contain []string)
	expectedResources := []string{"stream", "catalog", "meta"}
	resourcesSlice, ok := response.Resources.([]string)
	if !ok {
		t.Errorf("Expected Resources to be []string, got %T", response.Resources)
	} else {
		if len(resourcesSlice) != len(expectedResources) {
			t.Errorf("Expected %d resources, got %d", len(expectedResources), len(resourcesSlice))
		}
		for i, expectedResource := range expectedResources {
			if i >= len(resourcesSlice) || resourcesSlice[i] != expectedResource {
				t.Errorf("Expected resource[%d] '%s', got '%s'", i, expectedResource, resourcesSlice[i])
			}
		}
	}

	// Test logo URL contains domain
	expectedLogoSuffix := "/assets/night/android-chrome-256x256.png"
	expectedLogo := domain + expectedLogoSuffix
	if response.Logo != expectedLogo {
		t.Errorf("Expected Logo '%s', got '%s'", expectedLogo, response.Logo)
	}

	// Test contact email
	if response.ContactEmail != "support@webtor.io" {
		t.Errorf("Expected ContactEmail 'support@webtor.io', got '%s'", response.ContactEmail)
	}
}

func TestManifest_GetManifest_WithDifferentDomain(t *testing.T) {
	domain := "https://custom.domain.com"
	manifest := NewManifest(domain, nil, false)

	ctx := context.Background()
	response, err := manifest.GetManifest(ctx)

	if err != nil {
		t.Fatalf("GetManifest failed: %v", err)
	}

	// Verify logo uses the custom domain
	expectedLogo := domain + "/assets/night/android-chrome-256x256.png"
	if response.Logo != expectedLogo {
		t.Errorf("Expected Logo '%s', got '%s'", expectedLogo, response.Logo)
	}

	// Other fields should remain the same
	if response.Id != "org.stremio.webtor.io" {
		t.Errorf("ID should not change with different domain")
	}
	if response.Name != "Webtor.io" {
		t.Errorf("Name should not change with different domain")
	}
}

func TestManifest_ImplementsInterface(t *testing.T) {
	manifest := NewManifest("https://test.com", nil, false)

	// Verify it implements ManifestService interface
	_, ok := interface{}(manifest).(ManifestService)
	if !ok {
		t.Error("Manifest should implement ManifestService interface")
	}
}

func TestManifest_CatalogIDConstant(t *testing.T) {
	// Test that the catalogID constant is used correctly
	domain := "https://test.com"
	manifest := NewManifest(domain, nil, false)

	ctx := context.Background()
	response, err := manifest.GetManifest(ctx)

	if err != nil {
		t.Fatalf("GetManifest failed: %v", err)
	}

	// Verify all catalogs use the catalogID constant
	for i, catalog := range response.Catalogs {
		if catalog.Id != catalogID {
			t.Errorf("Catalog[%d] should use catalogID constant '%s', got '%s'", i, catalogID, catalog.Id)
		}
	}
}

// TestManifestDescriptionKeepsToTheFacts: a stream starts once the swarm
// has delivered enough of the file, which takes from seconds to minutes, so
// the addon card must not promise an instant start. Nor may it quote the
// site's free cap: streams through Webtor's servers need a paid plan here.
func TestManifestDescriptionKeepsToTheFacts(t *testing.T) {
	for _, try := range []string{"", offerOf(1), offerOf(2)} {
		d := strings.ToLower(manifestWith(t, try).Description)
		for _, banned := range []string{"instant", "no downloading", "just click and play", "mbit/s", "free plan"} {
			if strings.Contains(d, banned) {
				t.Errorf("description says %q: %q", banned, d)
			}
		}
		if !strings.Contains(d, "needs a paid webtor plan") {
			t.Errorf("description should say that playing through Webtor needs a paid plan: %q", d)
		}
	}
}

// offerOf is the offer of n titles as the handler gives it to the manifest.
func offerOf(n int) string {
	return i18n.NewHelper(i18n.New(os.DirFS("../../locales"))).Tnw("en", "stremio.try.offer", n)
}

func manifestWith(t *testing.T, try string) *ManifestResponse {
	t.Helper()
	ms, err := (&Builder{domain: "https://webtor.io"}).BuildManifestService(&auth.User{}, true, try)
	if err != nil {
		t.Fatal(err)
	}
	m, err := ms.GetManifest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// An offer is one more sentence after today's text and another version, by which
// Stremio takes the new text; nothing else of the manifest changes.
func TestManifestOffersATry(t *testing.T) {
	plain := manifestWith(t, "")
	if plain.Version != "0.1.0" || plain.Description != manifestDescription {
		t.Errorf("without an offer: %s %q", plain.Version, plain.Description)
	}
	for n, want := range map[int]string{
		1: " Try one\u00a0movie or episode without a subscription.",
		2: " Try two\u00a0movies or episodes without a subscription.",
	} {
		m := manifestWith(t, offerOf(n))
		if m.Version != "0.2.0" || m.Description != manifestDescription+want {
			t.Errorf("%d: %s %q, want 0.2.0 ending in %q", n, m.Version, m.Description, want)
		}
		m.Version, m.Description = plain.Version, plain.Description
		if !reflect.DeepEqual(m, plain) {
			t.Errorf("%d: more than the version and the text changed: %+v", n, m)
		}
	}
}

// The manifest without a trial title to offer, without an addon token and with
// one, byte for byte as Stremio has installed it. The golden is not recorded
// again.
func TestManifestIsUnchanged(t *testing.T) {
	var got bytes.Buffer
	for _, hasToken := range []bool{false, true} {
		m, err := NewManifest("https://webtor.io", &auth.User{}, hasToken).GetManifest(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(&got).Encode(m); err != nil {
			t.Fatal(err)
		}
	}
	const golden = "testdata/manifest.golden.jsonl"
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != string(want) {
		t.Errorf("the manifest changed from %s:\n%s", golden, got.String())
	}
}
