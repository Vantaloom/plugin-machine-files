# Vantaloom plugin-machine-files

Standalone repository for Vantaloom plugin `builtin.machine-files`, written in Go.

- Local development expects the main repository checked out at `../../Vantaloom-ui`: the Go SDK and the generated protocol code come from there (`replace` in `go.mod`).
- Built and released across 6 platforms (`linux/darwin/windows × amd64/arm64`) via GitHub Actions.
- Consumed by Vantaloom via cross-repo release manifest (`machine-files-release-manifest.json`).
- Versions 3.1.x were written in Rust. That source is in the Git history.
