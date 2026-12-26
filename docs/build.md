# Build

The programs for Windows (x64), macOS (Apple Silicon) and Linux (x64) are in `bin/`. Only for other systems do you have to build one.

## For another system

For example on an Intel Mac, or on Linux on ARM. With git and [Go](https://go.dev/dl/) 1.24 or later:

```
git clone --depth 1 https://github.com/wpydcr/agent-hub
cd agent-hub
go build -trimpath -o "bin/agent-hub-$(go env GOOS)-$(go env GOARCH)" .
cd ..
```

Then [install it from this folder](install.md#the-download-does-not-finish), from the second line on. To update it later, run `git pull` in the folder and build again first.

## The programs in bin/

They are built with Go 1.27.4, the version that the first line asks for. In a fresh clone, on Windows in Git Bash:

```
export CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4
GOOS=windows GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags "-s -w" -o bin/agent-hub.exe .
GOOS=darwin GOARCH=arm64 go build -trimpath -buildvcs=false -ldflags "-s -w" -o bin/agent-hub-darwin-arm64 .
GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags "-s -w" -o bin/agent-hub-linux-amd64 .
git -c core.fileMode=false status --short bin
```

The same source gives the same bytes, wherever you build it. When the last line prints nothing, the programs in `bin/` are the ones that this source gives.
