// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package mesh

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/bbotella/NemoTerminal/internal/privatefile"
	"github.com/bbotella/NemoTerminal/pkg/proto"
)

const window = 5 * time.Minute

type pending struct {
	request proto.PairRequest
	done    chan struct{}
	outcome string
}

type pairState struct {
	node                              *instance
	address, problem, token, provider string
	corrupt                           bool
	until                             time.Time
	timer                             *time.Timer
	request                           *pending
	refused                           map[string]bool
	devices                           map[string]proto.PairDevice
	guests                            map[string]*guestState
	clients                           clientState
}

func validDevice(id string) bool {
	h, ok := strings.CutPrefix(id, "nodekey:")
	if !ok || len(h) != 64 {
		return false
	}
	_, err := hex.DecodeString(h)
	return err == nil && strings.ToLower(h) == h
}

func cleanName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			continue
		}
		if b.Len()+len(string(r)) > 64 {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func machine(name string) string {
	if name = cleanName(name); name != "" {
		return name
	}
	host, _ := os.Hostname()
	if name = cleanName(host); name != "" {
		return name
	}
	return "Nemo"
}

func (g *Gateway) deviceFile() string { return filepath.Join(g.cfg.Dir, "pair", "devices.json") }

type deviceList struct {
	Provider string                      `json:"provider,omitempty"`
	Devices  map[string]proto.PairDevice `json:"devices"`
}

// Store the selection with the same atomic rename as the grants. Changing
// the executable search order later must not replace a paired identity.
func (g *Gateway) saveDevices(devices map[string]proto.PairDevice) error {
	provider := g.pair.provider
	if len(devices) == 0 {
		provider = ""
	} else if provider == "" {
		switch {
		case strings.HasPrefix(g.pair.address, "tc"):
			provider = "pair-native"
		case strings.HasPrefix(g.pair.address, "rx"):
			provider = "pair-rex"
		default:
			return errors.New("unknown pairing address")
		}
	}
	if err := privatefile.Write(g.deviceFile(), deviceList{provider, devices}); err != nil {
		return err
	}
	g.pair.devices = devices
	g.pair.provider = provider
	return nil
}

func (g *Gateway) loadPair() {
	p := &g.pair
	p.devices = map[string]proto.PairDevice{}
	p.guests = map[string]*guestState{}
	p.clients.init()
	if g.cfg.Dir == "" {
		return
	}
	var raw json.RawMessage
	err := privatefile.Read(g.deviceFile(), &raw)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var saved deviceList
	if err == nil {
		err = json.Unmarshal(raw, &saved)
	}
	if err == nil && saved.Devices == nil {
		// Early development builds stored the map on its own.
		err = json.Unmarshal(raw, &saved.Devices)
	}
	if saved.Provider != "" && saved.Provider != "pair-rex" && saved.Provider != "pair-native" {
		err = errors.New("invalid pairing provider")
	}
	devices := saved.Devices
	for id, d := range devices {
		if !validDevice(id) || d.ID != id {
			err = errors.New("invalid pairing state")
		}
	}
	if err != nil || devices == nil {
		p.corrupt = true
		p.problem = "cannot read private device list"
		return
	}
	p.devices = devices
	p.provider = saved.Provider
}

func (g *Gateway) PairStatus(local bool) proto.PairingStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statusLocked(local)
}

func (g *Gateway) statusLocked(local bool) proto.PairingStatus {
	p := &g.pair
	s := proto.PairingStatus{State: "off"}
	if !local {
		return s
	}
	s.Error = p.problem
	if p.node != nil {
		s.State = "starting"
	}
	if p.address != "" {
		s.State = "on"
	}
	if p.until.After(time.Now()) {
		s.OpenUntil = p.until.UTC().Format(time.RFC3339Nano)
		if p.request != nil {
			r := p.request.request
			s.Request = &r
		}
	}
	live := map[string]bool{}
	for c := range g.streams {
		if c.node == p.node {
			live[c.caller.NodeID] = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(p.devices)) {
		d := p.devices[id]
		d.Connected = live[id]
		s.Devices = append(s.Devices, d)
	}
	for _, key := range slices.Sorted(maps.Keys(p.guests)) {
		guest := p.guests[key]
		if g.liveGuestLocked(key) == nil {
			continue
		}
		s.Guests = append(s.Guests, proto.PairGuest{ID: key, ClientID: guest.binding.Client, AdmittedAt: guest.at.UTC().Format(time.RFC3339Nano), Connected: guest.active != 0})
	}
	return s
}

func (g *Gateway) pairSettings(role string) map[string]string {
	settings := map[string]string{}
	if g.cfg.RelayURL != "" {
		settings["relay_list_url"] = g.cfg.RelayURL
	}
	if role != "" {
		settings["role"] = role
	}
	return settings
}

func (g *Gateway) pairReady(ctx context.Context) *proto.Error {
	g.mu.Lock()
	p := &g.pair
	switch {
	case g.closed:
		g.mu.Unlock()
		return proto.Errorf("conflict", "server stopping")
	case !g.policy.Pair:
		g.mu.Unlock()
		return proto.Errorf("blocked_by_device_policy", "device pairing is disabled by policy")
	case p.corrupt:
		g.mu.Unlock()
		return proto.Errorf("internal", "cannot read private device list")
	case p.address != "":
		g.mu.Unlock()
		return nil
	}
	node, program := p.node, p.provider
	if program == "" {
		program = "pair"
	}
	g.mu.Unlock()
	if node == nil {
		if g.cfg.Dir == "" {
			return proto.Errorf("not_supported", "pairing requires a state directory")
		}
		if err := privatefile.Dir(filepath.Join(g.cfg.Dir, "pair")); err != nil {
			return proto.Errorf("internal", "cannot create private device storage")
		}
		child, e := g.startWith(ctx, "pair", program, "pair", g.pairSettings(""))
		if e != nil {
			return e
		}
		node = child
		g.mu.Lock()
		p.node = node
		p.problem = ""
		g.mu.Unlock()
		go g.monitor(node)
	}
	select {
	case <-node.ready:
	case <-ctx.Done():
	case <-time.After(30 * time.Second):
	}
	g.mu.Lock()
	ok := p.node == node && p.address != ""
	if !ok && p.node == node {
		g.disconnectLocked(node, "")
		p.node = nil
		p.problem = "pairing did not come online"
	}
	g.mu.Unlock()
	if ok {
		return nil
	}
	node.proc.Close()
	return proto.Errorf("timeout", "pairing did not come online")
}

func (g *Gateway) Restore(ctx context.Context) {
	g.op.Lock()
	defer g.op.Unlock()
	g.mu.Lock()
	restore := !g.closed && g.policy.Pair && len(g.pair.devices) > 0
	g.mu.Unlock()
	if restore {
		if e := g.pairReady(ctx); e != nil {
			g.mu.Lock()
			if g.pair.node == nil && len(g.pair.devices) > 0 && g.policy.Pair && !g.closed {
				g.pair.problem = e.Message
			}
			g.mu.Unlock()
		}
	}
}

func (g *Gateway) Open(ctx context.Context, name string) (proto.PairReply, *proto.Error) {
	g.op.Lock()
	defer g.op.Unlock()
	if e := g.pairReady(ctx); e != nil {
		return proto.PairReply{}, e
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pair.address == "" {
		return proto.PairReply{}, proto.Errorf("conflict", "pairing unavailable")
	}
	return g.inviteLocked(machine(name)), nil
}

func (g *Gateway) inviteLocked(name string) proto.PairReply {
	g.closeInviteLocked("closed")
	p := &g.pair
	token := proto.NewToken()
	p.token = token
	p.refused = map[string]bool{}
	p.until = time.Now().Add(window)
	p.timer = time.AfterFunc(window, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if p.token == token {
			g.closeInviteLocked("expired")
			g.stopUnusedLocked()
		}
	})
	q := url.Values{"n": {name}, "a": {p.address}, "t": {token}}
	return proto.PairReply{Link: "rex://pair?" + q.Encode(), Status: g.statusLocked(true)}
}

func (g *Gateway) finishRequestLocked(reason string) {
	if r := g.pair.request; r != nil {
		r.outcome = reason
		close(r.done)
		g.pair.request = nil
	}
}

func (g *Gateway) closeInviteLocked(reason string) {
	p := &g.pair
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	g.finishRequestLocked(reason)
	p.until = time.Time{}
	p.token = ""
	p.refused = nil
}

// Let a long poll receive its closing response before disposing of the
// idle listener. A new window or guest cancels this retirement.
func (g *Gateway) stopUnusedLocked() {
	p := &g.pair
	node := p.node
	unused := func() bool { return p.node == node && len(p.devices) == 0 && len(p.guests) == 0 && p.token == "" }
	if node == nil || !unused() {
		return
	}
	time.AfterFunc(500*time.Millisecond, func() {
		g.mu.Lock()
		if !unused() {
			g.mu.Unlock()
			return
		}
		p.node = nil
		p.address = ""
		g.disconnectLocked(node, "")
		g.mu.Unlock()
		node.proc.Close()
	})
}

func (g *Gateway) disablePairLocked() []*instance {
	p := &g.pair
	g.closeInviteLocked("closed")
	for _, guest := range p.guests {
		guest.timer.Stop()
	}
	clear(p.guests)
	node := p.node
	g.disconnectLocked(node, "")
	p.node = nil
	p.address = ""
	return append(p.clients.closeLocked(), node)
}

func (g *Gateway) Decide(op, id string) (proto.PairReply, *proto.Error) {
	g.op.Lock()
	defer g.op.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	p := &g.pair
	fail := func(code, msg string) (proto.PairReply, *proto.Error) {
		return proto.PairReply{}, proto.Errorf(code, "%s", msg)
	}
	if op != "close" && !validDevice(id) {
		return fail("bad_request", "invalid device_id")
	}
	if !p.until.After(time.Now()) {
		g.closeInviteLocked("expired")
	}
	if g.closed {
		return fail("conflict", "server stopping")
	}
	if !g.policy.Pair && op != "close" && op != "remove" {
		return fail("blocked_by_device_policy", "device pairing disabled")
	}
	switch op {
	case "close":
		g.closeInviteLocked("closed")
	case "reject", "confirm":
		if p.request == nil || p.request.request.DeviceID != id {
			return fail("not_found", "no matching pairing request")
		}
		if op == "reject" {
			p.refused[id] = true
			g.finishRequestLocked("rejected")
			break
		}
		devices := maps.Clone(p.devices)
		devices[id] = proto.PairDevice{ID: id, Name: p.request.request.Name, PairedAt: time.Now().UTC().Format(time.RFC3339Nano)}
		if g.saveDevices(devices) != nil {
			return fail("internal", "could not save the approved device")
		}
		g.closeInviteLocked("allowed")
	case "remove":
		if _, ok := p.devices[id]; !ok {
			return fail("not_found", "unknown paired device")
		}
		devices := maps.Clone(p.devices)
		delete(devices, id)
		if g.saveDevices(devices) != nil {
			return fail("internal", "could not remove the device")
		}
		g.disconnectLocked(p.node, id)
		g.endDeviceLocked(id)
	default:
		return fail("bad_request", "unknown pairing operation")
	}
	g.stopUnusedLocked()
	return proto.PairReply{Status: g.statusLocked(true)}, nil
}

// Removing access is synchronous. Give the now-closed streams a chance
// to deliver their TCP close before evicting the underlying route, which
// otherwise drops even the last packets. Never disconnect a replacement.
func (g *Gateway) endDeviceLocked(id string) {
	p := g.pair.node
	if p == nil {
		return
	}
	time.AfterFunc(250*time.Millisecond, func() {
		g.mu.Lock()
		_, paired := g.pair.devices[id]
		gone := g.activeLocked(p) && !paired && g.liveGuestLocked(id) == nil && (g.pair.request == nil || g.pair.request.request.DeviceID != id)
		g.mu.Unlock()
		if gone {
			disconnectDevice(p, id)
		}
	})
}

func disconnectDevice(p *instance, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = p.proc.Call(ctx, map[string]any{"type": "pair.disconnect", "device_key": id})
}

func (g *Gateway) canPairLocked(id string) bool {
	if !validDevice(id) {
		return false
	}
	if _, ok := g.pair.devices[id]; ok {
		return true
	}
	return g.liveGuestLocked(id) != nil || g.pair.until.After(time.Now()) && !g.pair.refused[id]
}

func (g *Gateway) pairHTTP(w http.ResponseWriter, r *http.Request, id string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	reply := func(state, code string) {
		m := map[string]string{"state": state}
		if code != "" {
			m["code"] = code
		}
		if state != "waiting" && state != "allowed" {
			m["reason"] = state
			m["error"] = "pairing " + state
			w.WriteHeader(http.StatusForbidden)
		}
		_ = json.NewEncoder(w).Encode(m)
	}
	if !validDevice(id) || r.Header.Get("Origin") != "" {
		reply("refused", "")
		return
	}
	var req struct{ Token, Name string }
	if r.Method == http.MethodPost {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
		if err != nil || json.Unmarshal(data, &req) != nil {
			reply("refused", "")
			return
		}
	} else if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	g.mu.Lock()
	p := &g.pair
	fail := func(state string) { g.mu.Unlock(); reply(state, "") }
	if g.closed || !g.policy.Pair {
		fail("closed")
		return
	}
	if _, ok := p.devices[id]; ok {
		g.mu.Unlock()
		reply("allowed", "")
		return
	}
	if p.refused[id] {
		fail("rejected")
		return
	}
	if p.token == "" || !p.until.After(time.Now()) {
		fail("closed")
		return
	}
	if g.liveGuestLocked(id) != nil {
		fail("refused")
		return
	}
	if r.Method == http.MethodPost {
		if subtle.ConstantTimeCompare([]byte(req.Token), []byte(p.token)) != 1 {
			fail("refused")
			return
		}
		if p.request == nil {
			number, e := rand.Int(rand.Reader, big.NewInt(1000000))
			if e != nil {
				fail("unavailable")
				return
			}
			p.request = &pending{done: make(chan struct{}), request: proto.PairRequest{DeviceID: id, Name: cleanName(req.Name), Code: fmt.Sprintf("%06d", number.Int64()), RequestedAt: time.Now().UTC().Format(time.RFC3339Nano)}}
		}
	}
	pending := p.request
	if pending == nil || pending.request.DeviceID != id {
		fail("busy")
		return
	}
	g.mu.Unlock()
	if r.Method == http.MethodPost {
		reply("waiting", pending.request.Code)
		return
	}
	select {
	case <-pending.done:
		reply(pending.outcome, "")
	case <-r.Context().Done():
		return
	case <-time.After(20 * time.Second):
		reply("waiting", pending.request.Code)
	}
}
