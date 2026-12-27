package onepassword

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	op "github.com/1password/onepassword-sdk-go"

	"github.com/nema-im/tacet/internal/backend"
)

// fake is an in-memory 1Password with call counters.
type fake struct {
	vaults []op.VaultOverview
	items  map[string]op.Item // by item ID
	calls  map[string]int
	putErr error
}

func newFake() *fake {
	sec := "sec1"
	return &fake{
		vaults: []op.VaultOverview{{ID: "v1", Title: "Nema Prod"}, {ID: "v2", Title: "Shared"}, {ID: "v3", Title: "Dup"}, {ID: "v4", Title: "dup"}},
		items: map[string]op.Item{
			"i1": {ID: "i1", VaultID: "v1", Title: "nema/slack", Category: op.ItemCategoryAPICredentials,
				Sections: []op.ItemSection{{ID: sec, Title: "Webhooks"}},
				Fields: []op.ItemField{
					{ID: "f1", Title: "CLIENT_SECRET", FieldType: op.ItemFieldTypeConcealed, Value: "cs"},
					{ID: "f2", Title: "SIGNING", SectionID: &sec, FieldType: op.ItemFieldTypeConcealed, Value: "sig"},
				}},
			"i2": {ID: "i2", VaultID: "v2", Title: "GitLab", Fields: []op.ItemField{{ID: "credential", Title: "credential", FieldType: op.ItemFieldTypeConcealed, Value: "glpat"}}},
		},
		calls: map[string]int{},
	}
}

func (f *fake) ListVaults(context.Context) ([]op.VaultOverview, error) {
	f.calls["vaults"]++
	return f.vaults, nil
}
func (f *fake) ListItems(_ context.Context, vaultID string) ([]op.ItemOverview, error) {
	f.calls["items"]++
	var out []op.ItemOverview
	for _, it := range f.items {
		if it.VaultID == vaultID {
			out = append(out, op.ItemOverview{ID: it.ID, Title: it.Title, VaultID: it.VaultID})
		}
	}
	return out, nil
}
func (f *fake) GetItem(_ context.Context, vaultID, itemID string) (op.Item, error) {
	f.calls["get"]++
	it, ok := f.items[itemID]
	if !ok || it.VaultID != vaultID {
		return op.Item{}, errors.New("no such item")
	}
	// hand out a copy, as the SDK does
	it.Fields = append([]op.ItemField(nil), it.Fields...)
	it.Sections = append([]op.ItemSection(nil), it.Sections...)
	return it, nil
}
func (f *fake) PutItem(_ context.Context, it op.Item) (op.Item, error) {
	f.calls["put"]++
	if f.putErr != nil {
		return op.Item{}, f.putErr
	}
	it.Version++
	f.items[it.ID] = it
	return it, nil
}
func (f *fake) CreateItem(_ context.Context, p op.ItemCreateParams) (op.Item, error) {
	f.calls["create"]++
	id := fmt.Sprintf("new%d", len(f.items))
	it := op.Item{ID: id, VaultID: p.VaultID, Title: p.Title, Category: p.Category, Fields: p.Fields, Sections: p.Sections, Tags: p.Tags, Websites: p.Websites}
	if p.Notes != nil {
		it.Notes = *p.Notes
	}
	f.items[id] = it
	return it, nil
}

func ref(t *testing.T, s string) backend.Ref {
	t.Helper()
	r, err := backend.ParseRef(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func get(t *testing.T, b *Backend, s string) (string, error) {
	t.Helper()
	v, err := b.Get(context.Background(), ref(t, s))
	return string(v), err
}

func TestGet(t *testing.T) {
	f := newFake()
	b := newWithAPI(f)
	cases := map[string]string{
		"op://Nema Prod/nema/slack/CLIENT_SECRET": "", // item title with "/" cannot be addressed by title
		"op://nema prod/i1/client_secret":         "cs",
		"op://v1/i1/f1":                           "cs",
		"op://Nema Prod/i1/Webhooks/SIGNING":      "sig",
		"op://Nema Prod/i1/SIGNING":               "sig",
		"op://Shared/GitLab/credential":           "glpat",
	}
	for r, want := range cases {
		got, err := get(t, b, r)
		if want == "" {
			if err == nil {
				t.Errorf("%s: expected an error, got %q", r, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", r, got, err, want)
		}
	}
	if f.calls["vaults"] != 1 || f.calls["get"] != 2 {
		t.Errorf("lookups not cached: %v", f.calls)
	}
}

func TestNotFoundAndErrors(t *testing.T) {
	b := newWithAPI(newFake())
	ctx := context.Background()

	_, err := get(t, b, "op://Shared/Nope/x")
	if !errors.Is(err, backend.ErrNotFound) {
		t.Errorf("missing item: %v", err)
	}
	_, err = get(t, b, "op://Shared/GitLab/nope")
	if !errors.Is(err, backend.ErrNotFound) {
		t.Errorf("missing field: %v", err)
	}
	_, err = get(t, b, "op://Private/GitLab/credential")
	if err == nil || errors.Is(err, backend.ErrNotFound) || !strings.Contains(err.Error(), "vault") {
		t.Errorf("missing vault must be a configuration error, got %v", err)
	}
	if ok, err := b.Exists(ctx, ref(t, "op://Private/x/y")); ok || err == nil {
		t.Errorf("exists with missing vault: %v %v", ok, err)
	}
	if ok, err := b.Exists(ctx, ref(t, "op://Shared/GitLab/nope")); ok || err != nil {
		t.Errorf("exists with missing field: %v %v", ok, err)
	}
	if _, err := get(t, b, "op://dup/x/y"); err == nil || !strings.Contains(err.Error(), "use the ID") {
		t.Errorf("ambiguous vault: %v", err)
	}
	for _, bad := range []string{"op://a/b", "op://a/b/c/d/e", "op://a//c", "op://a/b/c?attribute=otp"} {
		if _, err := get(t, b, bad); err == nil {
			t.Errorf("%s: expected an error", bad)
		}
	}
}

func TestSet(t *testing.T) {
	f := newFake()
	b := newWithAPI(f)
	ctx := context.Background()
	set := func(r, v string) {
		t.Helper()
		if err := b.Set(ctx, ref(t, r), []byte(v)); err != nil {
			t.Fatalf("set %s: %v", r, err)
		}
	}

	set("op://Shared/GitLab/credential", "rotated")
	if f.items["i2"].Fields[0].Value != "rotated" || f.calls["put"] != 1 {
		t.Fatalf("update: %+v", f.items["i2"])
	}

	set("op://Shared/GitLab/EXTRA", "x")
	fl := f.items["i2"].Fields
	if len(fl) != 2 || fl[1].Title != "EXTRA" || fl[1].FieldType != op.ItemFieldTypeConcealed || fl[1].SectionID != nil {
		t.Fatalf("new field: %+v", fl)
	}

	set("op://Shared/GitLab/Deploy/KEY", "k")
	it := f.items["i2"]
	if len(it.Sections) != 1 || it.Sections[0].Title != "Deploy" || *it.Fields[2].SectionID != it.Sections[0].ID {
		t.Fatalf("new section: %+v", it)
	}

	set("op://Nema Prod/nema-dhl-prod/API_KEY", "a")
	set("op://Nema Prod/nema-dhl-prod/API_SECRET", "b")
	if f.calls["create"] != 1 {
		t.Fatalf("item created %d times", f.calls["create"])
	}
	for _, it := range f.items {
		if it.Title == "nema-dhl-prod" {
			if len(it.Fields) != 2 || it.Tags[0] != "tacet" || it.Category != op.ItemCategoryAPICredentials {
				t.Fatalf("created item: %+v", it)
			}
		}
	}
	if v, err := get(t, b, "op://Nema Prod/nema-dhl-prod/API_SECRET"); err != nil || v != "b" {
		t.Fatalf("read back: %q %v", v, err)
	}

	if err := b.Set(ctx, ref(t, "op://Private/x/y"), []byte("v")); err == nil || !strings.Contains(err.Error(), "does not create vaults") {
		t.Fatalf("set into missing vault: %v", err)
	}
}

func TestFailedPutDropsCache(t *testing.T) {
	f := newFake()
	b := newWithAPI(f)
	f.putErr = errors.New("conflict")
	if err := b.Set(context.Background(), ref(t, "op://Shared/GitLab/credential"), []byte("new")); err == nil {
		t.Fatal("expected an error")
	}
	f.putErr = nil
	if v, _ := get(t, b, "op://Shared/GitLab/credential"); v != "glpat" {
		t.Fatalf("cache kept the unsaved value: %q", v)
	}
}

func TestList(t *testing.T) {
	b := newWithAPI(newFake())
	ctx := context.Background()
	vaults, err := b.List(ctx, "")
	if err != nil || strings.Join(vaults, ",") != "Dup/,Nema Prod/,Shared/,dup/" {
		t.Fatalf("vaults: %v %v", vaults, err)
	}
	items, _ := b.List(ctx, "Shared")
	if strings.Join(items, ",") != "GitLab/" {
		t.Fatalf("items: %v", items)
	}
	fields, err := b.List(ctx, "v1/i1")
	joined := strings.Join(fields, ",")
	if err != nil || joined != "CLIENT_SECRET  (concealed),Webhooks/SIGNING  (concealed)" {
		t.Fatalf("fields: %v %v", fields, err)
	}
	if strings.Contains(joined, "cs") || strings.Contains(joined, "sig") {
		t.Fatal("list showed a value")
	}
}

func TestSignInNeedsCredentials(t *testing.T) {
	t.Setenv("TACET_HOME", t.TempDir())
	for _, k := range []string{"OP_SERVICE_ACCOUNT_TOKEN", "TACET_OP_TOKEN_FILE", "TACET_OP_ACCOUNT", "OP_ACCOUNT"} {
		t.Setenv(k, "")
	}
	_, err := New("test").Get(context.Background(), ref(t, "op://a/b/c"))
	if err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Fatalf("got %v", err)
	}
}

func TestServiceAccountToken(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TACET_HOME", dir)
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "")
	t.Setenv("TACET_OP_TOKEN_FILE", "")
	if tok, err := serviceAccountToken(); tok != "" || err != nil {
		t.Fatalf("no token configured: %q, %v", tok, err)
	}
	f := filepath.Join(dir, TokenFileName)
	if err := os.WriteFile(f, []byte("ops_file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if tok, err := serviceAccountToken(); tok != "ops_file" || err != nil {
		t.Fatalf("default file: %q, %v", tok, err)
	}
	if runtime.GOOS != "windows" {
		os.Chmod(f, 0o644)
		if _, err := serviceAccountToken(); err == nil {
			t.Fatal("a token file readable by others must be refused")
		}
	}
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "ops_env")
	if tok, _ := serviceAccountToken(); tok != "ops_env" {
		t.Fatalf("env must win: %q", tok)
	}
}

func TestSetItem(t *testing.T) {
	f := newFake()
	b := newWithAPI(f)
	ctx := context.Background()
	opts := backend.ItemOptions{Category: "DATABASE", Tags: []string{"tacet", "stage/prod"}, URL: "https://slack.com", Notes: "made by tacet add", Plain: true}
	if err := b.SetItem(ctx, ref(t, "op://Shared/nema.modules.slack - Slack App (prod)/client_id"), []byte("123"), opts); err != nil {
		t.Fatal(err)
	}
	var it op.Item
	for _, x := range f.items {
		if x.Title == "nema.modules.slack - Slack App (prod)" {
			it = x
		}
	}
	if it.Category != op.ItemCategoryDatabase || len(it.Tags) != 2 || it.Notes != "made by tacet add" ||
		len(it.Websites) != 1 || it.Websites[0].URL != "https://slack.com" || it.Fields[0].FieldType != op.ItemFieldTypeText {
		t.Fatalf("created: %+v", it)
	}
	// a second field on the existing item keeps its own type
	if err := b.SetItem(ctx, ref(t, "op://Shared/"+it.ID+"/client_secret"), []byte("s"), backend.ItemOptions{}); err != nil {
		t.Fatal(err)
	}
	if fl := f.items[it.ID].Fields; len(fl) != 2 || fl[1].FieldType != op.ItemFieldTypeConcealed {
		t.Fatalf("fields: %+v", fl)
	}
	if err := b.SetItem(ctx, ref(t, "op://Shared/x/y"), []byte("v"), backend.ItemOptions{Category: "Spaceship"}); err == nil {
		t.Fatal("unknown category must fail")
	}
}

func TestWebsiteRejected(t *testing.T) {
	msg := "invalid user input: encountered the following errors: Only items with a Login or Password category can contain websites for autofilling"
	if !websiteRejected(errors.New(msg)) {
		t.Fatal("not recognised")
	}
	if websiteRejected(errors.New("vault not found")) {
		t.Fatal("false positive")
	}
}
