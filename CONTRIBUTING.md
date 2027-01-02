# Contributing to Alex

Use a focused branch based on `main` or the requested release branch. Keep real user data, credentials, deployment addresses, workspace-specific paths and service files out of Git. Follow [the repository guide](AGENTS.md).

## Build and verify

Use Go 1.27.4, Node.js 24 or later, npm, Bash, Python 3 and golangci-lint 2.15. Install the locked packages with `npm --prefix web ci` and run `make build`. The Web bundle is embedded in the single `bin/alex` executable. Rebuild it whenever the Web source changes.

For quick checks run `go vet ./...`, `go test -race ./...` and `npm --prefix web run check`. Use `make regression` for the release gate. It builds an independent snapshot, runs the race detector and static checks, verifies the evaluation baseline and exercises the UI with a temporary Hub. Review each failed, skipped or missing case. Never run a live migration or contact real chat recipients as part of the test suite. See [the regression guide](tests/scenarios/README.md) and [the execution plan](docs/design/execution-plan.md).

Use [the deployment guide](docs/deploy.md) for a deployment. Do not put a live database in a checkout, even if it is ignored.

## Pictures in the README

The animated pictures are drawn by scripts, in two languages and for light, dark and narrow pages. After a change run `uv run docs/readme/src/build.py`. Run `node docs/readme/src/shot.mjs bin/alex` for new screenshots, which show the real app with made-up data. Do not edit the files in `docs/readme` by hand.

## Website

The page at <https://open-alex.github.io/alex/> is `site/page.html`, with both languages side by side as `[[English||中文]]`. Build it with `python3 site/build.py` and open it through a local web server, for example `python3 -m http.server -d site/out`. It takes its pictures from `docs/readme`. A push to `release/preview` that changes either of them publishes it.

## License of contributions

Unless you state otherwise, contributions you submit are licensed under the [Apache License 2.0](LICENSE), as its section 5 describes. Do not add code whose terms do not allow this. List third-party materials in [NOTICE](NOTICE).
