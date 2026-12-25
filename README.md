# operator-kit

Installs what a computer needs to run a clan's services. It holds the
install command and one list of versions
([cmd/setup/versions.env](cmd/setup/versions.env)); each service is its own
project's image.

With Docker installed, one command, the same on every computer:

```sh
docker run -d --name clan-operator --restart unless-stopped -v clan-operator:/data -p 127.0.0.1:8741:8741 -p 127.0.0.1:8750:8750 ghcr.io/interlinked-project/operator-kit:main
```

Then set the computer up at http://127.0.0.1:8750, a page only this computer
can open. Keys and data stay in the `clan-operator` volume. For its own
public name, add `-p 80:80 -p 443:443`. To update, remove the container, pull
the image and run the command again.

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
