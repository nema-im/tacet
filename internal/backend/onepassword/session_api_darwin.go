//go:build darwin && cgo

package onepassword

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	op "github.com/1password/onepassword-sdk-go"
)

// One request per connection. Never replay a request after sending it, since
// a write may already have succeeded even if the response was lost.
type request struct {
	Account, Method string
	VaultID, ItemID string
	Item            *op.Item
	Create          *op.ItemCreateParams
}

type response struct {
	Error  string             `json:",omitempty"`
	Vaults []op.VaultOverview `json:",omitempty"`
	Items  []op.ItemOverview  `json:",omitempty"`
	Item   op.Item
}

func (r request) invoke(a api) response {
	var out response
	var err error
	ctx := context.Background()
	switch {
	case r.Method == "vaults":
		out.Vaults, err = a.ListVaults(ctx)
	case r.Method == "items":
		out.Items, err = a.ListItems(ctx, r.VaultID)
	case r.Method == "get":
		out.Item, err = a.GetItem(ctx, r.VaultID, r.ItemID)
	case r.Method == "put" && r.Item != nil:
		out.Item, err = a.PutItem(ctx, *r.Item)
	case r.Method == "create" && r.Create != nil:
		out.Item, err = a.CreateItem(ctx, *r.Create)
	default:
		err = errors.New("invalid session request")
	}
	if err != nil {
		return response{Error: err.Error()}
	}
	return out
}

func (s session) serve(ln *net.UnixListener, idle time.Duration, signIn func() (api, error)) error {
	var a api
	deadline := time.Now().Add(idle)
	for {
		if err := ln.SetDeadline(deadline); err != nil {
			return err
		}
		c, err := ln.AcceptUnix()
		if err != nil {
			if e, ok := err.(net.Error); ok && e.Timeout() {
				return nil
			}
			return err
		}
		var req request
		c.SetReadDeadline(time.Now().Add(min(time.Until(deadline), 5*time.Second)))
		if s.verify(c) != nil || json.NewDecoder(io.LimitReader(c, 32<<20)).Decode(&req) != nil {
			c.Close()
			continue
		}
		// Do not accidentally route a write to another account, even
		// if the socket path was replaced.
		if req.Account != s.account {
			c.Close()
			continue
		}
		if req.Method == "lock" {
			ln.Close()
			err := json.NewEncoder(c).Encode(response{})
			c.Close()
			return err
		}
		if a == nil {
			a, err = signIn()
			if err != nil {
				ln.Close()
				json.NewEncoder(c).Encode(response{Error: err.Error()})
				c.Close()
				return err
			}
		}
		res := req.invoke(a)
		c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		json.NewEncoder(c).Encode(res)
		c.Close()
		deadline = time.Now().Add(idle)
	}
}

type sessionClient struct {
	session
	failed error
}

func exchange(c *net.UnixConn, req request) (response, error) {
	c.SetDeadline(time.Now().Add(2 * time.Minute))
	if err := json.NewEncoder(c).Encode(req); err != nil {
		return response{}, err
	}
	var res response
	if err := json.NewDecoder(c).Decode(&res); err != nil {
		return response{}, fmt.Errorf("1Password session: %w", err)
	}
	if res.Error != "" {
		return response{}, errors.New(res.Error)
	}
	return res, nil
}

func (s *sessionClient) call(ctx context.Context, req request) (response, error) {
	if err := ctx.Err(); err != nil {
		return response{}, err
	}
	if s.failed != nil {
		return response{}, s.failed
	}
	c, err := s.connect()
	if err != nil {
		return response{}, err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	req.Account = s.account
	res, err := exchange(c, req)
	// All lookups begin with the vault list. If authorization was declined,
	// do not prompt again for every remaining key in this command.
	if req.Method == "vaults" && err != nil {
		s.failed = err
	}
	return res, err
}

func (s *sessionClient) ListVaults(ctx context.Context) ([]op.VaultOverview, error) {
	r, err := s.call(ctx, request{Method: "vaults"})
	return r.Vaults, err
}
func (s *sessionClient) ListItems(ctx context.Context, vaultID string) ([]op.ItemOverview, error) {
	r, err := s.call(ctx, request{Method: "items", VaultID: vaultID})
	return r.Items, err
}
func (s *sessionClient) GetItem(ctx context.Context, vaultID, itemID string) (op.Item, error) {
	r, err := s.call(ctx, request{Method: "get", VaultID: vaultID, ItemID: itemID})
	return r.Item, err
}
func (s *sessionClient) PutItem(ctx context.Context, it op.Item) (op.Item, error) {
	r, err := s.call(ctx, request{Method: "put", Item: &it})
	return r.Item, err
}
func (s *sessionClient) CreateItem(ctx context.Context, p op.ItemCreateParams) (op.Item, error) {
	r, err := s.call(ctx, request{Method: "create", Create: &p})
	return r.Item, err
}
