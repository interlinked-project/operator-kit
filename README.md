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
docker run --pull always -d --name clan-operator --restart unless-stopped -v clan-operator:/data -p 127.0.0.1:8741:8741 -p 127.0.0.1:8750:8750 ghcr.io/interlinked-project/operator-kit:main
```

### Way 2: at your own domain name

Only for a server that has a domain name pointing to it and where nothing else
uses ports 80 and 443.

```sh
docker run --pull always -d --name clan-operator --restart unless-stopped -v clan-operator:/data -p 127.0.0.1:8741:8741 -p 127.0.0.1:8750:8750 -p 80:80 -p 443:443 ghcr.io/interlinked-project/operator-kit:main
```

### Your own relay

With way 1 members reach a computer through `call.inl.one`. A clan can run
its own relay instead, on any server with a public address. At your DNS
provider add two records once:

| Type | Name | Value |
|---|---|---|
| A | `relay.example.org` | the server's address |
| NS | `_acme-challenge.relay.example.org` | `relay.example.org` |

Then run one command on the server, with its address in place of
`SERVER_ADDRESS`:

```sh
docker run --pull always -d --name clan-relay --restart unless-stopped -v clan-relay:/data -p 443:443 -p 7000:7000 -p 3478:3478 -p 3478:3478/udp -p 49160-49199:49160-49199/udp -p SERVER_ADDRESS:53:53/udp -p SERVER_ADDRESS:53:53 ghcr.io/interlinked-project/operator-kit:main setup relay -name relay.example.org -clan C...
```

`docker logs clan-relay` shows a link that puts the relay on the clan's list
by one vote. Computers of the clan then find it by themselves. It also shows
the relay line; other computers paste it under "through a relay". The relay
serves only the clans given. Whoever runs a relay can read what passes through
it. If another web server holds 443, have it pass this name to the relay:
publish `-p 9443:443` and proxy to it. For another public port than 443,
change both numbers in `-p` and add `-port`.

A relay only relays. To have it also host calls, start it with `-owner C...`
(your account); then, on the clan's page, open the relay and switch on "Hosts
calls for clans". Members start a call through a gated link to a start page. Each clan has its
own, `/start/C.../` with the clan's address (`/start/` alone is the first
clan's), and a call uses only that clan's relays. The computer is also a relay
for calls (ports 3478 and 49160 to 49199). A calls service that is given the
clan finds it by itself, once the relay is on the clan's list.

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
