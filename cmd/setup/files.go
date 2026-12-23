package main

// The files setup writes. $ names are filled by Docker from .env.

const composeFile = `name: clan-operator
services:
  operator:
    image: ${CLAN_IMAGE}
    restart: unless-stopped
    depends_on: [store]
    environment:
      CLAN_VERSION: ${CLAN_IMAGE}
    command:
      - operator
      - -addr=0.0.0.0:8490
      - -clan=${CLANS}
      - -from=${CLAN_FROM}
      - -history=${HISTORY:-}
      - -store=http://store:8470
      - -dir=/data
      - -env=/keys/payer.env
      - -payer=operator
      - -page=http://page:8741
      - -public=${CLAN_PUBLIC:-}
    volumes:
      - data:/data
      - ./keys/payer.env:/keys/payer.env:ro
  store:
    image: ${CLAN_IMAGE}
    restart: unless-stopped
    command: [storage, serve]
    env_file: ./keys/store.env
    environment:
      ADDR: 0.0.0.0:8470
      DATA: /data
      ACCESS: /config/access.json
      SELF_URL: http://store:8470
    volumes:
      - store:/data
      - ./config/access.json:/config/access.json:ro
  page:
    image: ${PAGE_IMAGE}
    restart: unless-stopped
    environment:
      OPERATOR: http://operator:8490
      NO_DEMO: "1"
      PORT: "8741"
    ports: ["127.0.0.1:8741:8741"]
`

const relayServices = `  frpc:
    image: ghcr.io/fatedier/frpc:v0.71.1
    restart: unless-stopped
    command: [-c, /etc/frp/frpc.toml]
    env_file: ./keys/relay.env
    volumes:
      - ./relay/frpc.toml:/etc/frp/frpc.toml:ro
      - ./relay/ca.crt:/etc/frp/ca.crt:ro
  home-web:
    image: caddy:2
    restart: unless-stopped
    env_file: ./keys/relay.env
    volumes: ["./relay/Caddyfile:/etc/caddy/Caddyfile:ro"]
`

const volumes = `volumes:
  data:
  store:
`

const frpcFile = `serverAddr = "{{ .Envs.RELAY_ADDR }}"
serverPort = 7000
user = "{{ .Envs.RELAY_NAME }}"
metadatas.secret = "{{ .Envs.RELAY_SECRET }}"
loginFailExit = false
transport.tls.trustedCaFile = "/etc/frp/ca.crt"
transport.tls.serverName = "{{ .Envs.RELAY_TLS_NAME }}"

[[proxies]]
name = "web"
type = "http"
customDomains = ["{{ .Envs.RELAY_HOST }}"]
locations = ["/relay/{{ .Envs.RELAY_NAME }}/"]
localIP = "home-web"
localPort = 80
transport.bandwidthLimit = "1MB"
transport.bandwidthLimitMode = "server"
`

const caddyFile = `{
	auto_https off
}

:80 {
	header X-Relay-Home 1
	handle_path /relay/{$RELAY_NAME}/* {
		reverse_proxy operator:8490
	}
}
`
