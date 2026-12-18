# Licence files missing from build inputs

Some components compiled into nemo leave licence files out of the package the build fetches.
`tools/licenses` adds the files here to those components' entries.

- `uucode/`: the `licenses/` directory of uucode at commit
  `1fb73433bba5d93366c57f23ff2e9d7939746500`, the version libghostty-vt 1.1.0 pins
  (`https://deps.files.ghostty.org/uucode-1fb73433bba5d93366c57f23ff2e9d7939746500.tar.gz`, SHA-256
  `9e574f5b72c07f426eb31e2604860f22ba0fc5f9ccb44ef44e3212a5e9001828`). The copy in
  libghostty-vt's dependency bundle has only `LICENSE.md`, which points to these.
