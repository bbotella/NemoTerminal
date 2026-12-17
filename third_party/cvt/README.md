# CVT

<p>
    <picture>
	<img width="450" alt="CVT_promo_14" src="https://github.com/user-attachments/assets/6f59a52f-0e67-461a-8a5b-9f6bf43bb3f3" />
	</picture>
    <br>
    <a href="https://github.com/charmbracelet/cvt/releases"><img src="https://img.shields.io/github/release/charmbracelet/cvt.svg" alt="Latest Release"></a>
    <a href="https://pkg.go.dev/charm.land/cvt?tab=doc"><img src="https://pkg.go.dev/badge/charm.land/cvt?utm_source=godoc" alt="Go Docs"></a>
    <a href="https://github.com/charmbracelet/cvt/actions"><img src="https://github.com/charmbracelet/cvt/workflows/build/badge.svg" alt="Build Status"></a>
</p>

A virtual terminal emulator for Go. Feed it a program's output and it keeps the
screen up to date the way a real terminal would. Test terminal apps, drive them
from code, or embed a terminal inside your own TUI.

<p>
    <img width="600" alt="htop and a shell running side by side, each in its own cvt terminal inside a Bubble Tea program" src="./examples/showcase.gif" />
</p>

```go
term := cvt.NewEmulator(80, 24)
defer term.Close()

// Everything the terminal sends back to the program comes out of Read.
go io.Copy(io.Discard, term)

term.WriteString("\x1b[1;35mHello\x1b[m, world!\r\n")

fmt.Println(term.String())         // plain text
fmt.Println(term.Render())         // text with styles, as ANSI
fmt.Println(term.CursorPosition()) // (0,1)

cell := term.CellAt(0, 0)
fmt.Println(cell.Content, cell.Style.Fg == ansi.Magenta) // H true
```

> [!IMPORTANT]
> Keys, mouse events, pastes, and replies to queries (like "where
> is the cursor?") go out through an unbuffered pipe. Always read from the
> emulator, or `Write` will block the first time the program asks it something.

Install it with:

```sh
go get charm.land/cvt
```

The emulator tracks cells, styles, the cursor, colors, terminal modes, and
scrollback, so anything a program draws can be inspected or rendered again.

## Running a program

Connect the emulator to a PTY: program output goes into `Write`, and whatever
comes out of `Read` goes back to the program. This example uses
[`creack/pty`](https://github.com/creack/pty):

```go
cmd := exec.Command("ls", "-la")
ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 80, Rows: 24})
if err != nil {
	log.Fatal(err)
}
defer ptmx.Close()

term := cvt.NewEmulator(80, 24)
defer term.Close()

go io.Copy(ptmx, term) // input and replies to the program
io.Copy(term, ptmx)    // program output, until it exits

fmt.Println(term.Render())
```

Use `cvt.NewSafeEmulator` instead if you read the screen while output is still
coming in from another goroutine.

## Sending input

Input is encoded for the modes the program has turned on, then sent to it
through `Read`:

```go
term.SendKey(cvt.KeyPressEvent{Code: cvt.KeyUp})              // "\x1b[A"
term.SendKey(cvt.KeyPressEvent{Code: 'c', Mod: cvt.ModCtrl})  // "\x03"
term.SendText("hello")
term.Paste("one\ntwo") // bracketed if the program enabled bracketed paste
term.SendMouse(cvt.MouseClick{X: 10, Y: 2, Button: cvt.MouseLeft})
```

Mouse events are only sent when the program has enabled mouse tracking.

## Callbacks

```go
term.SetCallbacks(cvt.Callbacks{
	Title:     func(title string) { fmt.Println("title:", title) },
	Bell:      func() { fmt.Println("ding") },
	AltScreen: func(on bool) { fmt.Println("alt screen:", on) },
})
```

See the [docs](https://pkg.go.dev/github.com/charmbracelet/x/cvt) for everything
else: resizing, scrollback, colors, damage tracking, and custom sequence
handlers.

There are also a few [examples](./examples), including the one in the GIF above,
which runs two terminals side by side in a
[Bubble Tea](https://github.com/charmbracelet/bubbletea) program.

## Whatcha think?

We’d love to hear your thoughts on this project. Need help? We gotchu. You can
find us on:

- [Twitter](https://twitter.com/charmcli)
- [Slack][slack]
- [Discord][discord]
- [The Fediverse](https://mastodon.social/@charmcli)
- [Bluesky](https://bsky.app/profile/charm.land)

[slack]: https://charm.land/slack
[discord]: https://charm.land/discord

## License

[Apache 2.0](https://github.com/charmbracelet/cvt/raw/main/LICENSE.md)

---

Part of [Charm](https://charm.land).

<a href="https://charm.land/"><img alt="The Charm logo" width="400" src="https://stuff.charm.sh/charm-banner-softy.jpg" /></a>

<!--prettier-ignore-->
Charm热爱开源 • Charm loves open source
