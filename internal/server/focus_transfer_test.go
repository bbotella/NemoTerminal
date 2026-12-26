// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"testing"
)

// These cases use real API calls and the destinations observed on Rex 1.0.1.
// They avoid a shell and do not read the transferred window by accident.
func returnTab(t *testing.T, c *evConn, sid string) (string, string) {
	t.Helper()
	var win struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	c.call("session.new_window", map[string]any{
		"session_id": sid, "focus": true, "layout": &layout{Block: &blockSpec{Flavor: OnboardingFlavor}},
	}, &win)
	return win.WindowID, win.BlockIDs[0]
}

func checkReturnTab(t *testing.T, c *evConn, sid, closing, want string) {
	t.Helper()
	c.call("block.close", map[string]any{"session_id": sid, "block_id": closing}, nil)
	var view replayView
	c.call("session.view", map[string]any{"session_id": sid}, &view)
	if view.Active != want {
		t.Fatalf("returned to %s, want %s", view.Active, want)
	}
}

// covers: TREE-M-CLOSE-001 LAYOUT-TRANSFER-001
func TestReturnAfterTransfer(t *testing.T) {
	// Source tabs A, B and C were visited in that order. Move B to the
	// destination, then return it in the background. Close C. A visit
	// to B in the destination displaced the one in the source.
	for _, tc := range []struct {
		action               string
		bring, second, wantA bool
	}{
		{"none", true, false, false},
		{"attach", true, true, false},
		{"view", false, false, false},
		{"view", true, false, true},
		{"view", true, true, true},
		{"list_blocks", true, false, true},
		{"list_clients", true, true, true},
		{"help", true, false, true},
		{"focus_previous_pane", true, false, true},
		{"set_label", true, true, true},
		{"move_window", true, false, true},
		{"focus_block", false, false, true},
	} {
		t.Run(fmt.Sprintf("%s/bring=%t/second=%t", tc.action, tc.bring, tc.second), func(t *testing.T) {
			ts := startServer(t, nil)
			c := dial(t, ts)
			blank := &layout{Block: &blockSpec{Flavor: OnboardingFlavor}}
			src := c.createSession("src", blank)
			a := src.InitialWindows[0].WindowID
			// Give A a return visit, as in the trace. Attachment alone
			// does not add the first window to the return order.
			c.call("session.view", map[string]any{"session_id": src.SessionID}, nil)
			b, block := returnTab(t, c, src.SessionID)
			_, closing := returnTab(t, c, src.SessionID)
			dst := c.createSession("dst", blank).SessionID
			observer := c
			if tc.second {
				observer = dial(t, ts)
				if tc.action != "attach" {
					observer.attach(dst)
				}
			}
			move := func(from, to string, focus bool) {
				c.call("session.transfer_window", map[string]any{
					"session_id": from, "to_session_id": to, "window_id": b, "focus": focus,
				}, nil)
			}
			move(src.SessionID, dst, tc.bring)
			args := map[string]any{"session_id": dst}
			switch tc.action {
			case "focus_block":
				args["block_id"] = block
			case "move_window":
				args["window_id"] = b
			case "set_label":
				args["label"] = "dst"
			}
			if tc.action != "none" {
				observer.call("session."+tc.action, args, nil)
			}
			move(dst, src.SessionID, false)
			want := b
			if tc.wantA {
				want = a
			}
			checkReturnTab(t, c, src.SessionID, closing, want)
		})
	}
}

// covers: TREE-M-CLOSE-001
func TestReturnVisitBound(t *testing.T) {
	for _, other := range []bool{false, true} {
		for _, count := range []int{61, 62, 63} {
			t.Run(fmt.Sprintf("other=%t/count=%d", other, count), func(t *testing.T) {
				c := dial(t, startServer(t, nil))
				blank := &layout{Block: &blockSpec{Flavor: OnboardingFlavor}}
				src := c.createSession("src", blank)
				dst := c.createSession("dst", blank)
				a := src.InitialWindows[0]
				b, _ := returnTab(t, c, src.SessionID)
				_, closing := returnTab(t, c, src.SessionID)
				for _, id := range []string{a.BlockIDs[0], closing} {
					c.call("session.focus_block", map[string]any{"session_id": src.SessionID, "block_id": id}, nil)
				}
				sid, anchor := src.SessionID, closing
				if other {
					sid, anchor = dst.SessionID, dst.InitialWindows[0].BlockIDs[0]
				}
				for range count {
					var tmp struct {
						BlockIDs []string `json:"block_ids"`
					}
					c.call("session.new_split", map[string]any{
						"session_id": sid, "direction": "horizontal", "side": "after",
						"focus": true, "anchor_id": anchor, "layout": blank,
					}, &tmp)
					c.call("block.close", map[string]any{"session_id": sid, "block_id": tmp.BlockIDs[0]}, nil)
				}
				// C, each temporary pane and (only in the other session)
				// its anchor have all been visited more recently than A.
				want := a.WindowID
				if count >= 63 || (other && count >= 62) {
					want = b
				}
				checkReturnTab(t, c, src.SessionID, closing, want)
			})
		}
	}
}

// covers: TREE-M-CLOSE-001 LAYOUT-SWAP-001
func TestReturnAfterInitialView(t *testing.T) {
	// Mask off the initial read independently of all later reads.
	// In the absence of a visit to A, the vacated position points
	// at the third tab (which has B after the swap).
	for _, mask := range []int{0, 1, 14, 15} {
		t.Run(fmt.Sprintf("views=%04b", mask), func(t *testing.T) {
			c := dial(t, startServer(t, nil))
			blank := &layout{Block: &blockSpec{Flavor: OnboardingFlavor}}
			src := c.createSession("src", blank)
			observe := func(bit int) {
				if mask&bit != 0 {
					c.call("session.view", map[string]any{"session_id": src.SessionID}, nil)
				}
			}
			observe(1)
			_, b := returnTab(t, c, src.SessionID)
			observe(2)
			third, closing := returnTab(t, c, src.SessionID)
			observe(4)
			c.call("session.swap_blocks", map[string]any{
				"session_id": src.SessionID, "block_id": closing, "other_block_id": b,
			}, nil)
			observe(8)
			want := third
			if mask&1 != 0 {
				want = src.InitialWindows[0].WindowID
			}
			checkReturnTab(t, c, src.SessionID, closing, want)
		})
	}
}

// covers: TREE-LAYER-004 TREE-M-CLOSE-001
func TestReturnAfterInitialSplit(t *testing.T) {
	// Leave A and C before the active pane B. Without a visit to A
	// closing B falls back to C. A view of A or an explicit visit to
	// it wins until it falls out of the server's 64 most recent visits.
	for _, tc := range []struct {
		views, count int
		other, wantA bool
	}{
		{0, 0, false, false},
		{1, 0, false, true},
		{6, 0, false, false},
		{7, 0, false, true},
		{1, 61, false, true},
		{1, 62, false, true},
		{1, 63, false, false},
		{1, 61, true, true},
		{1, 62, true, false},
		{1, 63, true, false},
	} {
		t.Run(fmt.Sprintf("views=%03b/other=%t/count=%d", tc.views, tc.other, tc.count), func(t *testing.T) {
			c := dial(t, startServer(t, nil))
			blank := &layout{Block: &blockSpec{Flavor: OnboardingFlavor}}
			src := c.createSession("src", blank)
			other, anchor := "", ""
			if tc.other {
				dst := c.createSession("dst", blank)
				other, anchor = dst.SessionID, dst.InitialWindows[0].BlockIDs[0]
			}
			observe := func(bit int) {
				if tc.views&bit != 0 {
					c.call("session.view", map[string]any{"session_id": src.SessionID}, nil)
				}
			}
			split := func(sid, block, direction string, focus bool) string {
				t.Helper()
				var r struct {
					BlockIDs []string `json:"block_ids"`
				}
				c.call("session.new_split", map[string]any{
					"session_id": sid, "anchor_id": block, "layout": blank,
					"direction": direction, "side": "after", "focus": focus, "ratio": 0.5,
				}, &r)
				return r.BlockIDs[0]
			}
			a := src.InitialWindows[0].BlockIDs[0]
			observe(1)
			b := split(src.SessionID, a, "horizontal", true)
			observe(2)
			neighbour := split(src.SessionID, a, "vertical", false)
			observe(4)
			if !tc.other {
				other, anchor = src.SessionID, b
			}
			for range tc.count {
				tmp := split(other, anchor, "horizontal", true)
				c.call("block.close", map[string]any{"session_id": other, "block_id": tmp}, nil)
			}
			c.call("block.close", map[string]any{"session_id": src.SessionID, "block_id": b}, nil)
			var view replayView
			c.call("session.view", map[string]any{"session_id": src.SessionID}, &view)
			want := neighbour
			if tc.wantA {
				want = a
			}
			if got := view.Windows[0].Focused; got != want {
				t.Fatalf("focused %s, want %s", got, want)
			}
		})
	}
}
