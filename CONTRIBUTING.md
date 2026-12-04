# Contributing

Thanks for helping out. This is a small project — keep the process light.

English | [简体中文](CONTRIBUTING.zh-CN.md)

## Development setup

- Go 1.23+
- No Node.js required: the frontend is `web/app.js` + `styles.css` + `index.html`, embedded with `go:embed`

```bash
git clone https://github.com/kenote/opsbox.git
cd opsbox
make build   # bin/opsbox and bin/opsboxctl
make run
make test
make vet
```

## Before you submit

- `make vet` and `make test` must pass, and `gofmt` must be clean
- After changing the frontend, run `node --check web/app.js` at least once
- When adding an API, update the feature table in `README.md`; new app packages go under `internal/packages/builtin/<name>/` with both `manifest.yaml` and `compose.yaml.tmpl`

## Commit messages

- Chinese or English is fine. Prefer `type: summary`, e.g. `feat: support package export` or `fix: correct SSH port protection check`
- One commit should do one thing

## Pull requests

- Describe the motivation and how you tested it (real host or local mock are both fine)
- Screenshots are welcome for UI changes
- Do not include formatting changes unrelated to the feature

## Security

Please do not disclose vulnerability details in issues; report them privately as described in [SECURITY.md](SECURITY.md).
