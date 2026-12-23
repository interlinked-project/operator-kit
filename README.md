# operator-kit

Installs what a computer needs to run a clan's services. It holds the
install command and one list of versions
([cmd/setup/versions.env](cmd/setup/versions.env)); each service is its own
project's image.

In an empty folder, with Docker installed:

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

| Service | From |
|---|---|
| Clan service, storage | `clan` |
| Clan page | `clan-fe` |
| Relay connection (`-home`) | frp and Caddy |

Testnet only. The keys it makes hold no value.
