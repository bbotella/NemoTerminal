// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/coder/websocket"
	"github.com/spf13/cobra"
)

func newAudioCmd(g *globals, mic bool) *cobra.Command {
	role, short := "speaker", "Receive audio from a session's virtual speaker"
	if mic {
		role, short = "microphone", "Send PCM samples to a session's virtual microphone"
	}
	parent := &cobra.Command{Use: role, Short: short}
	type operation func(ctx context.Context, c *clientcore.Conn, sid, bid string, status proto.AudioStatus) error
	add := func(use, desc string, args cobra.PositionalArgs, op func(cmd *cobra.Command, args []string) (operation, func(), error), active bool) *cobra.Command {
		var sess string
		sub := &cobra.Command{Use: use, Short: desc, Args: args, RunE: func(cmd *cobra.Command, args []string) error {
			run, cleanup, e := op(cmd, args)
			if e != nil {
				return e
			}
			if cleanup != nil {
				defer cleanup()
			}
			return g.run(cmd, true, func(ctx context.Context, c *clientcore.Conn) error {
				sid, e := resolveSession(ctx, c, sess)
				if e != nil {
					return e
				}
				if e = attach(ctx, c, sid); e != nil {
					return e
				}
				bid, e := audioTarget(ctx, c, sid, role, active)
				if e != nil {
					return e
				}
				if bid == "" {
					fmt.Fprintf(cmd.OutOrStdout(), "No %s in this session yet.\n", role)
					return nil
				}
				st, e := readAudioStatus(ctx, c, sid, bid)
				if e != nil {
					return e
				}
				if !active {
					printAudioStatus(cmd.OutOrStdout(), st)
					return nil
				}
				// The reference creates the virtual device asynchronously.
				// Wait through initialization only, bounded by the RPC deadline.
				for !st.Ready && len(st.Problems) > 0 && st.Problems[0].Code == "starting" {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(100 * time.Millisecond):
					}
					st, e = readAudioStatus(ctx, c, sid, bid)
					if e != nil {
						return e
					}
				}
				if !st.Ready {
					printAudioStatus(cmd.ErrOrStderr(), st)
					return fmt.Errorf("the %s is not ready", role)
				}
				// A stream outlives the RPC deadline. Retain the command's
				// cancellation, including when a client is embedding the CLI.
				return run(cmd.Context(), c, sid, bid, st)
			})
		}}
		sub.Flags().StringVarP(&sess, "session", "s", "", "act on session SESSION")
		parent.AddCommand(sub)
		return sub
	}
	add("status", "Inspect the session's audio device", cobra.NoArgs, func(*cobra.Command, []string) (operation, func(), error) { return nil, nil, nil }, false)
	if mic {
		var wait bool
		sub := add("send FILE", "Play mono 16 kHz WAV, or raw s16le samples from -", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) (operation, func(), error) {
			r := cmd.InOrStdin()
			var cleanup func()
			if args[0] != "-" {
				f, err := os.Open(args[0])
				if err != nil {
					return nil, nil, err
				}
				pcm, e := microphoneWAV(f)
				if e != nil {
					f.Close()
					if e == errWAV {
						return nil, nil, usageErr("%s is not a WAV file", args[0])
					}
					return nil, nil, usageErr("%s: %s", args[0], e)
				}
				r = pcm
				cleanup = func() { _ = f.Close() }
			}
			return func(ctx context.Context, c *clientcore.Conn, sid, bid string, st proto.AudioStatus) error {
				dc, err := openAudio(ctx, g, c, sid, bid, proto.MicrophonePCM)
				if err != nil {
					return err
				}
				defer dc.Close()
				if wait {
					for !st.Listening {
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-time.After(300 * time.Millisecond):
						}
						check, done := context.WithTimeout(ctx, g.timeout)
						st, err = readAudioStatus(check, c, sid, bid)
						done()
						if err != nil {
							return err
						}
						if !st.Ready {
							return errors.New("microphone became unavailable")
						}
					}
				}
				n, err := sendSamples(ctx, dc.WS(), r)
				if err == nil {
					fmt.Fprintf(cmd.OutOrStdout(), "Sent %.1fs to the microphone.\n", float64(n)/32000)
				}
				return err
			}, cleanup, nil
		}, true)
		sub.Flags().BoolVar(&wait, "wait", false, "wait for a program to listen")
		var from string
		var keep bool
		var check bool
		access := &cobra.Command{
			Use: "access", Short: "Request audio input permission on this Mac", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				granted, e := audioAccess(cmd.Context())
				if e != nil {
					return e
				}
				if !granted {
					fmt.Fprintln(cmd.OutOrStdout(), "denied")
					return silentExit(1)
				}
				fmt.Fprintln(cmd.OutOrStdout(), "granted")
				return nil
			},
		}
		install := &cobra.Command{
			Use: "install", Short: "Install both virtual devices on this Mac (requires sudo and briefly interrupts audio)", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				result, e := audioInstall(cmd.Context(), from, !keep, check)
				if e != nil {
					return e
				}
				fmt.Fprintln(cmd.OutOrStdout(), result)
				return nil
			},
		}
		install.Flags().StringVar(&from, "from", "", "path to the NemoAudio.driver bundle from this build")
		install.Flags().BoolVar(&keep, "no-restart", false, "leave Core Audio running until the next manual reload")
		install.Flags().BoolVar(&check, "check", false, "check the bundle without installing or restarting anything")
		parent.AddCommand(access, install)
	} else {
		var duration time.Duration
		rec := add("record FILE", "Write the session speaker's stereo output to a WAV file", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) (operation, func(), error) {
			if duration < time.Millisecond || duration > 6*time.Hour {
				return nil, nil, usageErr("duration must be from 1ms to 6h")
			}
			return func(ctx context.Context, c *clientcore.Conn, sid, bid string, _ proto.AudioStatus) error {
				dc, e := openAudio(ctx, g, c, sid, bid, proto.SpeakerPCM)
				if e != nil {
					return e
				}
				defer dc.Close()
				n, e := receiveSamples(ctx, dc.WS(), args[0], duration)
				if e != nil {
					return e
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Saved %.1fs to %s.\n", float64(n)/(48000*4), safe(args[0]))
				return nil
			}, nil, nil
		}, true)
		rec.Flags().DurationVar(&duration, "duration", 10*time.Second, "record for DURATION")
	}
	return parent
}

func audioTarget(ctx context.Context, c *clientcore.Conn, sid, role string, active bool) (string, error) {
	var ls struct{ Blocks []lsBlock }
	if err := c.Call(ctx, "session.list_blocks", map[string]string{"session_id": sid}, &ls); err != nil {
		return "", err
	}
	flavor := "com.superlogical.audio." + role
	for _, b := range ls.Blocks {
		if b.Flavor == flavor {
			if active {
				req := map[string]any{"session_id": sid, "block_ids": []string{b.BlockID}, "mode": "take"}
				if err := c.Call(ctx, "session.own_block", req, nil); err != nil {
					return "", err
				}
			}
			return b.BlockID, nil
		}
	}
	if !active {
		return "", nil
	}
	var b lsBlock
	err := c.Call(ctx, "session.new_block", map[string]string{"session_id": sid, "flavor": flavor}, &b)
	return b.BlockID, err
}

func readAudioStatus(ctx context.Context, c *clientcore.Conn, sid, bid string) (proto.AudioStatus, error) {
	var st proto.AudioStatus
	err := c.Call(ctx, "block.method", map[string]string{"session_id": sid, "block_id": bid, "method": "status"}, &st)
	return st, err
}

func printAudioStatus(w io.Writer, st proto.AudioStatus) {
	state, flag := "listening", st.Listening
	if st.Flavor == "speaker" {
		state, flag = "playing", st.Playing
	}
	source := "none"
	if s := st.Source; s != nil {
		source = fmt.Sprintf("%s (streaming: %s)", s.ClientID, yesNo(s.Streaming))
	}
	rows := [][]string{{"backend", st.Backend}, {"ready", yesNo(st.Ready)}, {state, yesNo(flag)}, {"source", source}}
	if st.Device != "" {
		rows = append(rows, []string{"device", st.Device})
	}
	for _, problem := range st.Problems {
		rows = append(rows, []string{"problem", problem.Code}, []string{"", problem.Message})
	}
	for _, row := range rows {
		fmt.Fprintf(w, "%-11s%s\n", row[0], safe(row[1]))
	}
}

func openAudio(ctx context.Context, g *globals, c *clientcore.Conn, sid, bid, wire string) (*clientcore.DataConn, error) {
	begin, stop := context.WithTimeout(ctx, g.timeout)
	defer stop()
	return c.OpenData(begin, sid, bid, proto.DataRefAudio, wire)
}

func sendSamples(ctx context.Context, ws *websocket.Conn, r io.Reader) (int64, error) {
	sample := make([]byte, 640)
	var sent int64
	start := time.Now()
	for {
		n, err := io.ReadFull(r, sample)
		if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
			return sent, err
		}
		if n%2 != 0 {
			return sent, io.ErrUnexpectedEOF
		}
		if n > 0 {
			target := start.Add(time.Duration(sent+int64(n)) * time.Second / 32000)
			select {
			case <-ctx.Done():
				return sent, ctx.Err()
			case <-time.After(time.Until(target)):
			}
			if e := ws.Write(ctx, websocket.MessageBinary, sample[:n]); e != nil {
				return sent, e
			}
			sent += int64(n)
		}
		if err != nil {
			if limited, ok := r.(*io.LimitedReader); ok && limited.N != 0 {
				return sent, io.ErrUnexpectedEOF
			}
			return sent, ws.Write(ctx, websocket.MessageBinary, nil)
		}
	}
}

type audioFrameReader interface {
	Read(context.Context) (websocket.MessageType, []byte, error)
}

// The recording deadline bounds wall time. The speaker can omit silent
// buffers, so only received samples contribute to a recording's duration.
func receiveSamples(ctx context.Context, ws audioFrameReader, path string, duration time.Duration) (int64, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(path)
		}
	}()
	if _, err = f.Write(wavHeader(48000, 2, 0)); err != nil {
		return 0, err
	}
	live, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	var size int64
	for {
		kind, b, e := ws.Read(live)
		if e != nil {
			if live.Err() == context.DeadlineExceeded && ctx.Err() == nil {
				break
			}
			return 0, e
		}
		if kind != websocket.MessageBinary || len(b)%4 != 0 {
			return 0, fmt.Errorf("invalid stereo PCM frame")
		}
		if len(b) == 0 {
			break
		}
		if size+int64(len(b)) > 1<<32-1-36 {
			return 0, fmt.Errorf("recording exceeds WAV size limit")
		}
		n, e := f.Write(b)
		if e != nil {
			return 0, e
		}
		size += int64(n)
	}
	if _, err = f.WriteAt(wavHeader(48000, 2, uint32(size)), 0); err != nil {
		return 0, err
	}
	if err = f.Close(); err != nil {
		return 0, err
	}
	ok = true
	return size, nil
}
