# Build

With Go installed, from the repository root:

```
go test ./...
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/agent-hub.exe .
GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o bin/agent-hub-darwin-arm64 .
GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/agent-hub-linux-amd64 .
```

For another system, build `bin/agent-hub-<os>-<arch>` the same way (`<os>` and `<arch>` as Go names them, e.g. `darwin`/`amd64`).
