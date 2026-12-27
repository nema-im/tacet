// Package onepassword is the backend for op:// references, using the
// official 1Password SDK.
//
// A reference names a field the way 1Password's own secret references do:
//
//	op://<vault>/<item>/<field>
//	op://<vault>/<item>/<section>/<field>
//
// Vaults, items, sections and fields are matched by ID, else by title
// (ignoring case). tacet never decides where anything goes: it only reads
// and writes the field a reference names. Setting a value creates the item
// or field if it is missing; vaults are never created.
//
// Sign-in, in this order:
//   - OP_SERVICE_ACCOUNT_TOKEN, TACET_OP_TOKEN_FILE (a file holding the
//     token) or ~/.config/tacet/op-token: a service account, for CI and
//     servers. The default file must not be readable by group or others.
//   - TACET_OP_ACCOUNT, OP_ACCOUNT or `tacet config set op-account`: the account name as shown in the
//     1Password desktop app; the app asks for approval (Touch ID etc.).
//     Needs a build with cgo, which is the default on macOS.
package onepassword

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	op "github.com/1password/onepassword-sdk-go"

	"github.com/nema-im/tacet/internal/backend"
	"github.com/nema-im/tacet/internal/config"
)

// Scheme is the reference scheme of this backend.
const Scheme = "op"

// errNoVault means the vault of a reference cannot be seen. It is not
// ErrNotFound: the reference or the access is wrong, not just the value missing.
var errNoVault = errors.New("vault not found or not shared with this account (tacet does not create vaults)")

// api is the part of the SDK tacet uses; tests replace it.
type api interface {
	ListVaults(ctx context.Context) ([]op.VaultOverview, error)
	ListItems(ctx context.Context, vaultID string) ([]op.ItemOverview, error)
	GetItem(ctx context.Context, vaultID, itemID string) (op.Item, error)
	PutItem(ctx context.Context, item op.Item) (op.Item, error)
	CreateItem(ctx context.Context, params op.ItemCreateParams) (op.Item, error)
}

// Backend reads and writes fields in 1Password. Lookups are cached for the
// life of the process, so resolving many fields of one item costs one fetch.
type Backend struct {
	version string

	mu     sync.Mutex
	api    api
	apiErr error
	once   sync.Once

	vaults []op.VaultOverview
	items  map[string][]op.ItemOverview // by vault ID
	full   map[string]op.Item           // by vault ID + "/" + item ID
}

// New returns a backend that signs in on first use. version is reported to
// 1Password as the integration version.
func New(version string) *Backend {
	return &Backend{version: version, items: map[string][]op.ItemOverview{}, full: map[string]op.Item{}}
}

func newWithAPI(a api) *Backend {
	b := New("test")
	b.once.Do(func() {})
	b.api = a
	return b
}

func (b *Backend) client(ctx context.Context) (api, error) {
	b.once.Do(func() { b.api, b.apiErr = signIn(ctx, b.version) })
	return b.api, b.apiErr
}

func signIn(ctx context.Context, version string) (api, error) {
	token, err := serviceAccountToken()
	if err != nil {
		return nil, err
	}
	account := config.OPAccount()

	switch {
	case token != "":
		return newSDK(ctx, version, op.WithServiceAccountToken(token))
	case account != "":
		return desktopClient(ctx, version, account)
	default:
		return nil, errors.New("not signed in: set OP_SERVICE_ACCOUNT_TOKEN, TACET_OP_TOKEN_FILE or put the token in " + TokenFileName + " in the tacet directory for a service account, or for the 1Password app run `tacet config set op-account <account>` (or set TACET_OP_ACCOUNT)")
	}
}

func newSDK(ctx context.Context, version string, auth op.ClientOption) (api, error) {
	c, err := op.NewClient(ctx, op.WithIntegrationInfo("tacet", version), auth)
	if err != nil {
		return nil, fmt.Errorf("1Password sign-in: %w", err)
	}
	return sdk{c}, nil
}

// sdk adapts the SDK client to api.
type sdk struct{ c *op.Client }

func (s sdk) ListVaults(ctx context.Context) ([]op.VaultOverview, error) {
	return s.c.Vaults().List(ctx)
}
func (s sdk) ListItems(ctx context.Context, vaultID string) ([]op.ItemOverview, error) {
	return s.c.Items().List(ctx, vaultID)
}
func (s sdk) GetItem(ctx context.Context, vaultID, itemID string) (op.Item, error) {
	return s.c.Items().Get(ctx, vaultID, itemID)
}
func (s sdk) PutItem(ctx context.Context, item op.Item) (op.Item, error) {
	return s.c.Items().Put(ctx, item)
}
func (s sdk) CreateItem(ctx context.Context, p op.ItemCreateParams) (op.Item, error) {
	return s.c.Items().Create(ctx, p)
}

// path is a parsed op:// reference.
type path struct {
	vault, item, section, field string
}

func parsePath(ref backend.Ref) (path, error) {
	if ref.Scheme != Scheme {
		return path{}, fmt.Errorf("not an %s reference: %s", Scheme, ref)
	}
	if strings.ContainsAny(ref.Path, "?#") {
		return path{}, fmt.Errorf("%s: query parameters are not supported", ref)
	}
	parts := strings.Split(ref.Path, "/")
	for _, p := range parts {
		if strings.TrimSpace(p) == "" {
			return path{}, fmt.Errorf("%s: empty segment", ref)
		}
	}
	switch len(parts) {
	case 3:
		return path{vault: parts[0], item: parts[1], field: parts[2]}, nil
	case 4:
		return path{vault: parts[0], item: parts[1], section: parts[2], field: parts[3]}, nil
	}
	return path{}, fmt.Errorf("%s: expected op://vault/item/field or op://vault/item/section/field", ref)
}

// match finds the one entry whose ID equals want, else whose title equals it
// ignoring case. Two entries with the same title are an error: the
// reference must then use the ID.
func match[T any](kind, want string, list []T, id, title func(T) string) (T, bool, error) {
	var zero T
	for _, e := range list {
		if id(e) == want {
			return e, true, nil
		}
	}
	var found []T
	for _, e := range list {
		if strings.EqualFold(title(e), want) {
			found = append(found, e)
		}
	}
	switch len(found) {
	case 0:
		return zero, false, nil
	case 1:
		return found[0], true, nil
	}
	return zero, false, fmt.Errorf("%d %ss are titled %q; use the ID instead", len(found), kind, want)
}

func (b *Backend) loadVaults(ctx context.Context, a api) error {
	if b.vaults != nil {
		return nil
	}
	v, err := a.ListVaults(ctx)
	if err != nil {
		return err
	}
	if v == nil {
		v = []op.VaultOverview{}
	}
	b.vaults = v
	return nil
}

func (b *Backend) loadItems(ctx context.Context, a api, vaultID string) ([]op.ItemOverview, error) {
	if list, ok := b.items[vaultID]; ok {
		return list, nil
	}
	list, err := a.ListItems(ctx, vaultID)
	if err != nil {
		return nil, err
	}
	b.items[vaultID] = list
	return list, nil
}

func (b *Backend) vault(ctx context.Context, a api, name string) (op.VaultOverview, error) {
	if err := b.loadVaults(ctx, a); err != nil {
		return op.VaultOverview{}, err
	}
	v, ok, err := match("vault", name, b.vaults,
		func(v op.VaultOverview) string { return v.ID },
		func(v op.VaultOverview) string { return v.Title })
	if err != nil {
		return v, err
	}
	if !ok {
		return v, fmt.Errorf("%q: %w", name, errNoVault)
	}
	return v, nil
}

func (b *Backend) itemOverview(ctx context.Context, a api, vaultID, name string) (op.ItemOverview, bool, error) {
	list, err := b.loadItems(ctx, a, vaultID)
	if err != nil {
		return op.ItemOverview{}, false, err
	}
	return match("item", name, list,
		func(i op.ItemOverview) string { return i.ID },
		func(i op.ItemOverview) string { return i.Title })
}

func (b *Backend) item(ctx context.Context, a api, vaultID, itemID string) (op.Item, error) {
	key := vaultID + "/" + itemID
	if it, ok := b.full[key]; ok {
		return it, nil
	}
	it, err := a.GetItem(ctx, vaultID, itemID)
	if err != nil {
		return it, err
	}
	b.full[key] = it
	return it, nil
}

func (b *Backend) remember(it op.Item) {
	b.full[it.VaultID+"/"+it.ID] = it
	list := b.items[it.VaultID]
	for i := range list {
		if list[i].ID == it.ID {
			list[i].Title = it.Title
			return
		}
	}
	b.items[it.VaultID] = append(list, op.ItemOverview{ID: it.ID, Title: it.Title, VaultID: it.VaultID, Category: it.Category})
}

// section finds the section a path names; "" means any section.
func section(it op.Item, name string) (op.ItemSection, bool, error) {
	return match("section", name, it.Sections,
		func(s op.ItemSection) string { return s.ID },
		func(s op.ItemSection) string { return s.Title })
}

// fieldIndex finds the field a path names in it.
func fieldIndex(it op.Item, p path) (int, bool, error) {
	var sectionID *string
	if p.section != "" {
		s, ok, err := section(it, p.section)
		if err != nil || !ok {
			return -1, false, err
		}
		sectionID = &s.ID
	}
	var candidates []int
	for i, f := range it.Fields {
		if sectionID != nil && (f.SectionID == nil || *f.SectionID != *sectionID) {
			continue
		}
		candidates = append(candidates, i)
	}
	idx, ok, err := match("field", p.field, candidates,
		func(i int) string { return it.Fields[i].ID },
		func(i int) string { return it.Fields[i].Title })
	if err != nil || !ok {
		return -1, false, err
	}
	return idx, true, nil
}

// lookup resolves a path to its item and field index.
func (b *Backend) lookup(ctx context.Context, ref backend.Ref) (api, op.VaultOverview, op.Item, int, error) {
	var none op.Item
	p, err := parsePath(ref)
	if err != nil {
		return nil, op.VaultOverview{}, none, -1, err
	}
	a, err := b.client(ctx)
	if err != nil {
		return nil, op.VaultOverview{}, none, -1, err
	}
	v, err := b.vault(ctx, a, p.vault)
	if err != nil {
		return a, v, none, -1, fmt.Errorf("%s: %w", ref, err)
	}
	ov, ok, err := b.itemOverview(ctx, a, v.ID, p.item)
	if err != nil {
		return a, v, none, -1, fmt.Errorf("%s: %w", ref, err)
	}
	if !ok {
		return a, v, none, -1, fmt.Errorf("%s: no item %q in vault %q: %w", ref, p.item, v.Title, backend.ErrNotFound)
	}
	it, err := b.item(ctx, a, v.ID, ov.ID)
	if err != nil {
		return a, v, none, -1, fmt.Errorf("%s: %w", ref, err)
	}
	idx, ok, err := fieldIndex(it, p)
	if err != nil {
		return a, v, it, -1, fmt.Errorf("%s: %w", ref, err)
	}
	if !ok {
		return a, v, it, -1, fmt.Errorf("%s: no field %q in item %q: %w", ref, p.field, it.Title, backend.ErrNotFound)
	}
	return a, v, it, idx, nil
}

// Get returns the field's value.
func (b *Backend) Get(ctx context.Context, ref backend.Ref) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _, it, idx, err := b.lookup(ctx, ref)
	if err != nil {
		return nil, err
	}
	return []byte(it.Fields[idx].Value), nil
}

// Exists reports whether the field exists. A missing vault is an error
// rather than "not stored", since it means the reference or the access is wrong.
func (b *Backend) Exists(ctx context.Context, ref backend.Ref) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _, _, _, err := b.lookup(ctx, ref)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, backend.ErrNotFound) {
		return false, nil
	}
	return false, err
}

// Set writes the field, creating the item, section or field when missing.
// New fields are concealed; new items are API credentials tagged "tacet".
func (b *Backend) Set(ctx context.Context, ref backend.Ref, value []byte) error {
	return b.SetItem(ctx, ref, value, backend.ItemOptions{Tags: []string{"tacet"}})
}

// categories maps the spellings people use (API_CREDENTIAL, api credential,
// ApiCredentials) to the SDK's categories.
var categories = map[string]op.ItemCategory{
	"apicredential": op.ItemCategoryAPICredentials, "apicredentials": op.ItemCategoryAPICredentials,
	"database": op.ItemCategoryDatabase, "server": op.ItemCategoryServer, "password": op.ItemCategoryPassword,
	"login": op.ItemCategoryLogin, "securenote": op.ItemCategorySecureNote, "sshkey": op.ItemCategorySSHKey,
	"softwarelicense": op.ItemCategorySoftwareLicense,
}

func category(name string) (op.ItemCategory, error) {
	if name == "" {
		return op.ItemCategoryAPICredentials, nil
	}
	k := strings.NewReplacer("_", "", " ", "", "-", "").Replace(strings.ToLower(name))
	c, ok := categories[k]
	if !ok {
		return "", fmt.Errorf("unknown 1Password category %q", name)
	}
	return c, nil
}

// SetItem is Set with the metadata a new item or field gets.
func (b *Backend) SetItem(ctx context.Context, ref backend.Ref, value []byte, opts backend.ItemOptions) error {
	cat, err := category(opts.Category)
	if err != nil {
		return err
	}
	ftype := op.ItemFieldTypeConcealed
	if opts.Plain {
		ftype = op.ItemFieldTypeText
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p, err := parsePath(ref)
	if err != nil {
		return err
	}
	a, v, it, idx, err := b.lookup(ctx, ref)
	if err != nil && !errors.Is(err, backend.ErrNotFound) {
		return err
	}

	// Item missing: create it with the one field.
	if it.ID == "" {
		params := op.ItemCreateParams{
			Category: cat,
			VaultID:  v.ID,
			Title:    p.item,
			Tags:     opts.Tags,
		}
		if opts.Notes != "" {
			notes := opts.Notes
			params.Notes = &notes
		}
		if opts.URL != "" {
			params.Websites = []op.Website{{URL: opts.URL, Label: "website", AutofillBehavior: op.AutofillBehaviorNever}}
		}
		f := op.ItemField{ID: newID(), Title: p.field, FieldType: ftype, Value: string(value)}
		if p.section != "" {
			s := op.ItemSection{ID: newID(), Title: p.section}
			params.Sections = []op.ItemSection{s}
			f.SectionID = &s.ID
		}
		params.Fields = []op.ItemField{f}
		created, err := a.CreateItem(ctx, params)
		if err != nil && len(params.Websites) > 0 && websiteRejected(err) {
			// 1Password only lets Login and Password items carry websites; for
			// other categories keep the address in the notes instead.
			params.Websites = nil
			notes := "Website: " + opts.URL
			if params.Notes != nil {
				notes = *params.Notes + "\n\n" + notes
			}
			params.Notes = &notes
			created, err = a.CreateItem(ctx, params)
		}
		if err != nil {
			return fmt.Errorf("%s: creating item: %w", ref, err)
		}
		b.remember(created)
		return nil
	}

	if idx >= 0 {
		it.Fields[idx].Value = string(value)
	} else {
		f := op.ItemField{ID: newID(), Title: p.field, FieldType: ftype, Value: string(value)}
		if p.section != "" {
			s, ok, err := section(it, p.section)
			if err != nil {
				return fmt.Errorf("%s: %w", ref, err)
			}
			if !ok {
				s = op.ItemSection{ID: newID(), Title: p.section}
				it.Sections = append(it.Sections, s)
			}
			f.SectionID = &s.ID
		}
		it.Fields = append(it.Fields, f)
	}
	updated, err := a.PutItem(ctx, it)
	if err != nil {
		// Drop the cached copy: it was changed in place and may be stale.
		delete(b.full, it.VaultID+"/"+it.ID)
		return fmt.Errorf("%s: saving item: %w", ref, err)
	}
	b.remember(updated)
	return nil
}

// List shows what lies below a reference prefix, without values:
// "" lists vaults, "vault" its items, "vault/item" its fields.
func (b *Backend) List(ctx context.Context, prefix string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a, err := b.client(ctx)
	if err != nil {
		return nil, err
	}
	prefix = strings.Trim(prefix, "/")
	var parts []string
	if prefix != "" {
		parts = strings.Split(prefix, "/")
	}
	if len(parts) == 0 {
		if err := b.loadVaults(ctx, a); err != nil {
			return nil, err
		}
		var out []string
		for _, v := range b.vaults {
			out = append(out, v.Title+"/")
		}
		sort.Strings(out)
		return out, nil
	}
	v, err := b.vault(ctx, a, parts[0])
	if err != nil {
		return nil, err
	}
	if len(parts) == 1 {
		list, err := b.loadItems(ctx, a, v.ID)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, i := range list {
			out = append(out, i.Title+"/")
		}
		sort.Strings(out)
		return out, nil
	}
	if len(parts) > 2 {
		return nil, errors.New("list a vault (op://Vault) or an item (op://Vault/Item)")
	}
	ov, ok, err := b.itemOverview(ctx, a, v.ID, parts[1])
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("no item %q in vault %q: %w", parts[1], v.Title, backend.ErrNotFound)
	}
	it, err := b.item(ctx, a, v.ID, ov.ID)
	if err != nil {
		return nil, err
	}
	titles := map[string]string{}
	for _, s := range it.Sections {
		titles[s.ID] = s.Title
	}
	var out []string
	for _, f := range it.Fields {
		name := f.Title
		if f.SectionID != nil && titles[*f.SectionID] != "" {
			name = titles[*f.SectionID] + "/" + f.Title
		}
		out = append(out, fmt.Sprintf("%s  (%s)", name, strings.ToLower(string(f.FieldType))))
	}
	sort.Strings(out)
	return out, nil
}

func newID() string {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// TokenFileName is the service account token file looked up in the tacet
// directory (~/.config/tacet) when no token is given otherwise.
const TokenFileName = "op-token"

// serviceAccountToken returns the service account token, or "" if none is
// configured.
func serviceAccountToken() (string, error) {
	if t := strings.TrimSpace(os.Getenv("OP_SERVICE_ACCOUNT_TOKEN")); t != "" {
		return t, nil
	}
	if f := os.Getenv("TACET_OP_TOKEN_FILE"); f != "" {
		data, err := os.ReadFile(f)
		if err != nil {
			return "", fmt.Errorf("TACET_OP_TOKEN_FILE: %w", err)
		}
		return strings.TrimSpace(string(data)), nil
	}
	home, err := config.Home()
	if err != nil {
		return "", nil
	}
	f := filepath.Join(home, TokenFileName)
	fi, err := os.Stat(f)
	if err != nil {
		return "", nil
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s is readable by others (mode %v); run chmod 600 %s", f, fi.Mode().Perm(), f)
	}
	data, err := os.ReadFile(f)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// websiteRejected reports whether 1Password refused an item because its
// category cannot hold websites.
func websiteRejected(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "can contain websites")
}
