# operator-kit

Installs what a computer needs to run a clan's services. It holds the
install command and one list of versions
([cmd/setup/versions.env](cmd/setup/versions.env)); each service is its own
project's image.

Docker must be installed. Choose **one** of the two ways and run only its
command.

### Way 1: through the relay

For any computer: a home computer, a laptop or a server. It needs no domain
name and no open ports.

```sh
docker run -d --name clan-operator --restart unless-stopped -v clan-operator:/data -p 127.0.0.1:8741:8741 -p 127.0.0.1:8750:8750 ghcr.io/interlinked-project/operator-kit:main
```

### Way 2: at your own domain name

Only for a server that has a domain name pointing to it and where nothing else
uses ports 80 and 443.

```sh
docker run -d --name clan-operator --restart unless-stopped -v clan-operator:/data -p 127.0.0.1:8741:8741 -p 127.0.0.1:8750:8750 -p 80:80 -p 443:443 ghcr.io/interlinked-project/operator-kit:main
```

### Your own relay

With way 1 members reach the computer through `call.inl.one`. A clan can run
its own relay from the same image, on a server with a name pointing to it.
Put the DNS provider's key in a file `relay.env` (for Cloudflare:
`CLOUDFLARE_DNS_API_TOKEN=...`), then:

```sh
docker run -d --name clan-relay --restart unless-stopped -v clan-relay:/data --env-file relay.env -p 7000:7000 -p 10443:10443 ghcr.io/interlinked-project/operator-kit:main setup relay -name relay.example.org -port 10443
```

`docker logs clan-relay` shows the relay line. Paste it on a computer's
settings page under "through a relay". Computers on a clan's list are let in
with nothing else to do. Whoever runs a relay can read what passes through
it.

### Set it up

On the computer itself, open http://127.0.0.1:8750 and choose the same way
there. Only that computer can open this page.

### If the computer is a server without a screen

Run this on your own computer, with the server's address, and leave it open.
Then open http://127.0.0.1:8750 on your own computer.

```sh
ssh -L 8750:127.0.0.1:8750 -L 8741:127.0.0.1:8741 user@server
```

### Update

Keys and data stay in the `clan-operator` volume. Run these, then the command
of your way again.

```sh
docker rm -f clan-operator
docker pull ghcr.io/interlinked-project/operator-kit:main
```

### A game for members

Tick **Run the game for members** on the settings page. The computer then
serves a brick game at its address plus `/game/`, to members of the clan
only. A founder of the clan makes a gated link on account.inl.one, for the
clan's members, to that address. A member opens the link and approves with
their passkey; the computer checks the pass and the approval on the ledger.
Nothing is saved.

### Separate containers instead

In an empty folder:

```sh
docker run --rm --user 0 -v "${PWD}:/out" \
  ghcr.io/interlinked-project/operator-kit:main setup -clan C...
docker compose up -d
```

The clan's past (members, old proposals) is copied from
`https://clan.inl.one` and checked against the ledger. Name another
operator with `-history https://...`. Stored files are not copied yet.

Add `-home` on a computer with no public address, then send the printed line
to whoever runs the relay. It holds no secret.

**Kubernetes:** add `-kube your.name.org` to write `kube/` instead, then
`kubectl apply -f kube/`. It needs an ingress controller, and cert-manager
with a ClusterIssuer (`-issuer`, default `letsencrypt`). The clan service
and storage run one copy each. Not tried on a cluster yet.

| Service | From |
|---|---|
| Clan service, storage | `clan` |
| Clan page | `clan-fe` |
| Relay connection (`-home`) | frp and Caddy |

Testnet only. The keys it makes hold no value.
