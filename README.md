# tomosu

Reliability engine and rules matrix. **Private during development.**

The name is a placeholder; see `branding.yaml` and `scripts/rename.sh`.

- Build brief and decisions: [`CLAUDE.md`](CLAUDE.md)
- Development guide: [`docs/development.md`](docs/development.md)
- **Try it yourself (no programming needed):** [`docs/try-it/`](docs/try-it/README.md)
- Scanning code: [`docs/scan.md`](docs/scan.md)
- Running the engine on live OpenTelemetry data, and its runtime signals: [`docs/runtime.md`](docs/runtime.md)
- Rules format and the code facts checks see: [`docs/rules-format.md`](docs/rules-format.md)
- Rule updates, including air-gapped installs: [`docs/air-gapped.md`](docs/air-gapped.md)

```bash
make deps snapshot          # build the binary with its rules embedded
./bin/tomosu scan path/to/python/service
```
