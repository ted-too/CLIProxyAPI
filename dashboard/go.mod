// This file only keeps Go tooling out of the dashboard: `go build ./...` and
// `go test ./...` in the repository root skip nested modules, and some npm
// packages ship .go files under node_modules.
module dashboard

go 1.24
