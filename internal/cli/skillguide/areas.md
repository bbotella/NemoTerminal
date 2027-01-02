# Running commands

Use `nemo new build -- make test` for independent work. To keep the current layout, choose a new tab with `nemo run -s build -- make test` or split a specific pane with `nemo split -s build -b ID --split right -- make test`. Use the returned IDs to observe the new command. `nemo wait --help` explains completion and timeouts. An exit code from the program can differ from a failed connection.

# Panes, windows and blocks

Inspect `nemo block ls -s SESSION --json` before choosing a target. `nemo block inspect -s SESSION ID` lists the available actions and shortcuts. A terminal accepts literal input with `nemo send -b ID TEXT`. To submit a complete line, use `nemo send -b ID --submit TEXT` once. `nemo capture -b ID` reads the screen. Check the content and the running program before sending more input.

# Clients and commands

Use `nemo client ls` to identify the user's connected app. Check `nemo actions` and `nemo keymap` for the effective actions and keys. Ask for the intended client when several fit. A server action can present a question to connected apps. A block action targets the invoking app and may also ask within the pane.

# Hosts

`nemo hosts` lists the names and addresses stored on the home server. Use `nemo -S LABEL ls` to inspect another server. `-S` selects the server handling the command. `-H` on a creation command selects where the block runs. Inspect `nemo block ls --local` when you only need blocks running here. A full endpoint such as `unix:///tmp/demo.sock` can also be used with `-S`.

# Port forwarding

Read `nemo forward new --help` before opening a listener. Check both endpoints and the bind address. Prefer loopback for local access. Keep the ID of the forwarding rule and check it with `nemo forward ls`. End a temporary rule when the work that needs it is complete.

# Files

Open a directory with `nemo block new com.superlogical.fs.browser '{"working_dir":"/tmp"}'`. Inspect the block before changing files. To read a file in a split, use `nemo block new com.superlogical.viewer.file '{"path":"/tmp/example.txt"}'`. Options can also come from `@path` or stdin with `-`. Use `nemo cp --help` to check the order of local and remote paths.

# API

Use `nemo api list` to discover the server methods and `nemo api describe session.view` for an input schema. Pass JSON as one argument to `nemo api call METHOD JSON`. A block has a separate method list. Use `nemo block types` to see the registered creators. Where supported, keep the same idempotency key across retries of the same operation.

# Events

`nemo events --help` lists the filters available for a session. Subscribe before starting the action that produces a short-lived event. Match on the full session or block ID and set a deadline. After a disconnect, inspect the current session before relying on an old event stream.
