// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

// methodDescriptions are nemo's one-line summaries of its control methods,
// sent as "description" in help.all (SRV-API-003). They are nemo's own
// words; spec/api keeps only structure.
var methodDescriptions = map[string]string{
	"block.close":                   "End a pane's program and remove the pane.",
	"block.event":                   "Deliver a focus, paste, key, mouse or wheel event to a pane's program.",
	"block.method":                  "Invoke one of a block's own methods and reply with what it returns.",
	"block_creator.list":            "Name the kinds of block this server can make, with their flavors.",
	"client.action":                 "Have a client do one of its named actions.",
	"client.inspect":                "Describe one connected client.",
	"client.key":                    "Press a key in a client as if the user had typed it.",
	"client.keymap":                 "Report what each key does in a client.",
	"client.list":                   "List the clients connected now.",
	"client.perform":                "Have a client do an action, by name, with arguments.",
	"client.reply":                  "Answer a call the server passed to this client.",
	"client.set_label":              "Rename this connection's client.",
	"client.set_script":             "Install or remove this connection's Lua script on a client.",
	"data.connect":                  "Open a byte stream on the data socket for a ticket.",
	"server.focus_history.reverse":  "Return to a previously focused pane.",
	"focus_history.reverse":         "Walk the focus history backwards to an earlier pane.",
	"help.all":                      "Describe every method, block type and schema this server offers.",
	"server.config_reload":          "Read the config file again and apply it.",
	"server.pairing.open":           "Offer a time-limited invitation from this device.",
	"server.pairing.close":          "Withdraw the current invitation and pending request.",
	"server.pairing.confirm":        "Approve the device after checking its verification code.",
	"server.pairing.reject":         "Decline the request and keep the invitation open.",
	"server.pairing.remove":         "Disconnect a device and delete its saved access.",
	"server.tailscale.enable":       "Start the personal Tailscale node or update its access policy.",
	"server.tailscale.disable":      "Stop the personal Tailscale node and keep its login.",
	"server.tailscale.login":        "Request an interactive sign-in link for the node.",
	"server.tailscale.logout":       "Sign the node out and disconnect its clients.",
	"server.tailscale.rename":       "Set the node's DNS label.",
	"server.pairing.admit":          "Ask a remote block host for a direct data connection for this client.",
	"server.plugin_restart":         "Reload one registered block plugin.",
	"session.prompt":                "Ask the client that invoked this block for text or choices.",
	"session.cancel_prompt":         "Withdraw a question from the block that asked it.",
	"server.diagnostics":            "Sample session, terminal and runtime resource use.",
	"server.status":                 "Report the server's version, uptime and counts.",
	"server.stop":                   "Shut the server down, ending every program.",
	"server.version":                "Report the server's version.",
	"server.whoami":                 "Report who this connection is and where it points.",
	"session.attach":                "Follow a session: get its view and then its events.",
	"session.attach_all":            "Follow every session, including ones made later.",
	"hosts.list":                    "List the server's hosts: those init.lua declares and those clients stored, by label.",
	"hosts.put":                     "Store a host in the server's list, or replace the one with its id.",
	"hosts.remove":                  "Take a host out of the server's list; a declared one stays hidden.",
	"session.bootstrap":             "Start a client in one call: status, sessions, attachments and data tickets.",
	"session.own_block":             "Take ownership of panes, or wait in line for it.",
	"session.disown_block":          "Give up ownership of panes, or leave their line.",
	"session.detach":                "Stop following a session.",
	"session.close_window":          "Close a window and end the programs in its panes.",
	"session.create":                "Make a session, optionally with its first windows.",
	"session.describe_block":        "Describe one pane: kind, label, state and methods.",
	"session.destroy":               "Remove a session and end all its programs.",
	"session.focus_block":           "Make a pane the focused one in its window.",
	"session.focus_direction":       "Move the focus to the neighboring pane on one side.",
	"session.focus_next_pane":       "Move the focus to the next pane in the window.",
	"session.focus_next_window":     "Make the next window the active one.",
	"session.focus_previous_pane":   "Move the focus to the previous pane in the window.",
	"session.focus_previous_window": "Make the previous window the active one.",
	"session.focus_window":          "Make a window the active one.",
	"session.list":                  "List the sessions with their IDs and labels.",
	"session.list_blocks":           "List a session's panes, placed or not.",
	"session.list_clients":          "List the clients following a session.",
	"session.move":                  "Change a session's place in the session order.",
	"session.move_block":            "Put a pane next to another pane.",
	"session.move_window":           "Change a window's place among its siblings.",
	"session.new_block":             "Start a block that no window shows yet.",
	"session.new_split":             "Split a pane or window and start a block in the new part.",
	"session.open_items":            "Open files and folders using a compatible viewer.",
	"session.new_window":            "Open a window with a layout of new blocks.",
	"session.new_layer":             "Open a floating layer of new blocks over a window.",
	"session.close_layer":           "Close a floating layer and end its blocks.",
	"session.raise_layer":           "Move a floating layer to the front, or just in front of another.",
	"session.lower_layer":           "Move a floating layer to the back, or just behind another.",
	"session.resize_layer":          "Give a floating layer new bounds.",
	"session.set_layer_state":       "Minimize a floating layer or show it again.",
	"session.float_block":           "Take a tiled block out into a floating layer of its own.",
	"session.detach_block":          "Take a block out of every window; it keeps running.",
	"session.resize_pane":           "Change how much of its split a pane takes.",
	"session.set_block_label":       "Rename a pane.",
	"session.set_label":             "Rename a session.",
	"session.set_window_label":      "Rename a window.",
	"session.swap_blocks":           "Exchange the places of two panes.",
	"session.transfer_window":       "Hand a window over to another session.",
	"session.view":                  "Reply with a session's current windows and layout.",
	"session.zoom_block":            "Let one pane fill its window, or stop doing so.",
	"client.undo_close":             "Bring back the pane, window or session this client closed last, while it can still be undone.",
	"session.help":                  "Describe the methods that act within one session, with their schemas.",
	"target.complete":               "Suggest sessions, windows, panes or clients whose name, position or short ID starts with some text.",
	"target.resolve":                "Turn names, IDs and positions into sessions, windows, panes or clients.",
}

// blockMethodDescriptions are nemo's summaries of the terminal block's
// methods, keyed by short name (SRV-API-003).
var blockMethodDescriptions = map[string]string{
	"input":                  "Send ordered text, pasted text and keys in one terminal write.",
	"drop":                   "Deliver files or text to the block.",
	"selected":               "Return the paths selected in this directory.",
	"menu":                   "List actions available at a particular position.",
	"drag":                   "Prepare selected entries for transfer.",
	"shortcuts":              "Inspect or dismiss this block's keyboard shortcuts.",
	"open":                   "Load the item at the requested index.",
	"status":                 "Report the state of this audio device.",
	"blob_read":              "Return a piece of a stored blob.",
	"capture":                "Return the screen and scrollback as text.",
	"clear":                  "Empty the screen and the scrollback.",
	"clipboard_read":         "Return what the program last put on the clipboard.",
	"download_begin":         "Get a ticket for streaming files out of the pane's machine.",
	"format":                 "Lay a chosen part of the screen out as text or styled output.",
	"input_mode":             "Report which input encodings the program asked for.",
	"list_dir":               "List a directory on the pane's machine.",
	"modes":                  "Report the terminal modes the program has set.",
	"ports":                  "List the ports the pane's programs listen on.",
	"process":                "Describe the pane's program and what runs in front of it.",
	"program_resume_records": "Return what the pane's programs left for starting them again.",
	"program_status":         "Report the state the program last announced.",
	"pwd":                    "Report the pane's working directory.",
	"reset":                  "Put the terminal back in its starting state.",
	"resize":                 "Set the terminal's size in cells.",
	"set_theme":              "Change the colors the terminal reports to its program.",
	"size":                   "Report the terminal's size.",
	"title":                  "Report the title the program set.",
	"upload_begin":           "Get a ticket for streaming files into the pane's machine.",
	"write":                  "Send bytes to the program as if typed.",
}

// blockActionText is, for each action a terminal block method offers, the
// title the reference shows and nemo's own description and search keywords
// (TREE-M-BLOCKS-002).
var blockActionText = map[string]struct{ title, description, keywords string }{
	"clear": {"Clear Terminal", "Wipe the screen and the scrollback, leaving the line being typed.", "terminal clear wipe screen scrollback history erase"},
	"reset": {"Reset Terminal", "Put the terminal back as it started, wiping the screen and the scrollback.", "terminal reset restart emulator scrollback wipe ris"},
}

// otherMethodDescriptions are nemo's summaries of the methods of the block
// types other than the terminal.
var otherMethodDescriptions = map[string]map[string]string{
	FSCreator: {
		"download_begin": "Get a ticket for a stream that sends files from the server's machine, as a tar.",
		"upload_begin":   "Get a ticket for a stream that writes a tar of files on the server's machine.",
	},
	TunnelCreator: {
		"info": "Say where the tunnel leads, who owns it and how many connections it carries.",
	},
	OnboardingCreator: {
		"set_step": "Move the walkthrough to a step, announcing it when it changes.",
		"state":    "Say which step the walkthrough is on.",
	},
}

// methodDescription is nemo's summary of a block type's method.
func methodDescription(creator, method string) string {
	if d, ok := otherMethodDescriptions[creator][method]; ok {
		return d
	}
	if desc := blockMethodDescriptions[method]; desc != "" {
		return desc
	}
	return actionTitle(method) + "."
}

// creatorText are nemo's titles and descriptions of the block types and
// their flavors, for block_creator.list (SRV-CREATOR-001).
var creatorText = map[string]struct{ title, description string }{
	BrowserFlavor:       {"File Browser", "Browse files and open them in another block."},
	ViewerCreator:       {"Viewer", "Inspect files in several formats."},
	ViewerFlavor:        {"File Viewer", "Read a file with text, table, hex and structured views."},
	AudioCreator:        {"Audio", "Connect client audio devices to a session."},
	MicrophoneFlavor:    {"Microphone", "Route an input device to the session."},
	SpeakerFlavor:       {"Speaker", "Receive output from the session."},
	FSCreator:           {"Files", "Handles on the server's files, for copying them to and from clients."},
	FSFlavor:            {"Filesystem", "Reads and writes files on the server's machine for a client."},
	OnboardingCreator:   {"Onboarding", "A walkthrough's place, which a graphical client draws."},
	OnboardingFlavor:    {"Onboarding", "Keeps the step of a walkthrough that sets up the app."},
	TerminalCreator:     {"Terminal", "Terminals that run programs on the server's machine."},
	TerminalShellFlavor: {"Shell", "Runs your login shell, or a program you name, in a terminal."},
	TunnelCreator:       {"Tunnel", "Carries connections between the server's machine and a client."},
	TunnelDial:          {"Dial", "Opens a connection on the server's side for each stream its owner starts."},
	TunnelListen:        {"Listen", "Accepts connections on the server's side and has its owner carry each."},
}
