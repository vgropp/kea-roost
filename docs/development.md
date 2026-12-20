# Build and test without Docker

[Back to the overview](../README.md)

The vendor table is not part of the repository. Fetch it once before the first
build, also before building the Docker image:

    go run ./cmd/oui-update

Then:

    go build -o kea-roost ./cmd/kea-roost
    go test ./...

To work on the interface without a real server, run it against the test double:

    go run ./cmd/fake-kea -listen 127.0.0.1:8000 &
    KEA_URL=http://127.0.0.1:8000 MANAGER_DATA_DIR=./data go run ./cmd/kea-roost

The first start prints a setup code for the first account, see [Accounts](accounts.md).

To also run the browser tests, which need a local Chromium or Chrome:

    go test -tags e2e ./internal/web

The integration tests run the manager against the real `kea-dhcp4` binary. Each
test starts a private server with a synthetic configuration, without any DHCP
interface, and restarts it to check what was stored. They are skipped if Kea is not
installed:

    go test -tags kea ./internal/manager

CI fails if the unit tests, those of `go test ./...`, cover less than 80 % of the Go
statements or less than 80 % of the branches, and lists both for each package in the
summary of the job. The browser tests and those against the real Kea do not count. To
check it before a push:

    go test -covermode=atomic -coverpkg=./... -coverprofile=coverage.out ./...
    go run ./cmd/coverage coverage.out

Go itself measures statements only. `cmd/coverage` derives the branches from how often
each block ran: an `if` needs a run with the condition true and one with it false, a
`switch` one for each case and one that matches none. Loops and the parts of `&&` and
`||` do not count.

The interface is plain JavaScript without a build step: the browser gets
`internal/web/static` as it is. ESLint and a TypeScript check of that JavaScript need
Node.js; the types for the check are in `internal/web/types` and are not served:

    npm ci
    npm run lint

What needs no page, such as formatting and sorting, is in `static/logic.js` and has unit
tests in `internal/web/jstest`. They run in Node.js itself, without a test framework, and
fail below 80 % of the lines or branches:

    npm test

The browser tests cover the rest and print how much of each script they ran.

`go test ./...` also checks the documentation against the code: links, anchors and
screenshots, the settings in [Configuration](configuration.md) and the rules in
[Diagnostics](diagnostics.md). The parsers of Kea answers have fuzz tests, whose seeds
run with every test; the fuzzing itself runs once a week in CI, or locally with, for
example:

    go test ./internal/kea -run '^$' -fuzz '^FuzzParseSubnets6$' -fuzztime 1m

The screenshots above are written by a test from invented data:

    SCREENSHOT_DIR=docs/screenshots go test -tags e2e -run TestScreenshots ./internal/web
