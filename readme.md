# comms-pbx

An IP PBX in Go, to replace Asterisk and FreePBX: one daemon (`pbxd`) and
three UIs (terminal, desktop, web) for admins, operators and users, built
on the local [goframework.io](https://goframework.io).

- What a PBX is and does: [docs/research/pbx.md](docs/research/pbx.md)
- What was decided, and the build plan: [docs/design.md](docs/design.md)
- What goframework.io lacks for it: [goframework-gaps.md](goframework-gaps.md)
- Pinned for later: [todo](todo)

## Status

Milestone 1 of the build plan (design D12): pbxd with its store (tenants,
users, sessions, the audit log), sign-in and roles, `pbxapi` over
goframework's application protocol, and `pbxctl`. SIP, media and the UIs
come next.

## Build

```sh
python3 ~/go/src/goframework.io/tools/app-workspace.py .   # once: go.work over the local goframework
./build.sh                                                 # bin/pbxd, bin/pbxctl
GOPROXY=off go test ./...
```

## Run

```sh
bin/pbxd &                                             # the user's folders; the machine's as root
bin/pbxctl tenants add --slug acme --name "Acme Inc."  # on pbxd's Unix socket: the machine's administrator
bin/pbxctl users add --login admin --role provider     # asks for the password
bin/pbxctl users add --login alice@acme --role admin
```

pbxd's Unix socket only lets in pbxd's own user and root, who act as the
install's provider. For UIs on other machines, add a listener to
`pbxd.json` in pbxd's config folder (`~/.config/comms-pbx/` for a user):

```json
{
  "listen": ["unix:///run/user/1000/comms-pbx/pbxd.sock", "wss://0.0.0.0:7444/clients"],
  "tls": {"certificate": "/etc/comms-pbx/cert.pem", "key": "/etc/comms-pbx/key.pem"}
}
```

Clients there sign in first:

```sh
export PBX_TOKEN=$(bin/pbxctl --daemon wss://pbx.example.com:7444/clients signin --login alice@acme)
bin/pbxctl --daemon wss://pbx.example.com:7444/clients users list --tenant acme
```
