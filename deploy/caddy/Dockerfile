# Caddy with a DNS provider module, for wildcard certificates (live previews
# and org subdomains). Built by deploy/docker-compose.dns.yml; pick the
# provider with CADDY_DNS_PROVIDER in deploy/.env, as named in
# https://github.com/caddy-dns (cloudflare, digitalocean, hetzner, duckdns, ...),
# and its version with CADDY_DNS_VERSION (a release tag, e.g. v0.2.4; required,
# so a build never takes whatever release is newest).
#
# Both images are pinned by digest. To move to a new Caddy release, change the
# tag and digest on both FROM lines, and CADDY_IMAGE's default in
# deploy/docker-compose.yml, to the values from
#   docker buildx imagetools inspect caddy:2.X.Y-builder
#   docker buildx imagetools inspect caddy:2.X.Y

FROM caddy:2.11.9-builder@sha256:409a9e515de42fb07fda78ac23b0c37f75d6a039858c399cad3de5c1c97eeeeb AS build
ARG CADDY_DNS_PROVIDER
ARG CADDY_DNS_VERSION
RUN test -n "$CADDY_DNS_PROVIDER" || { echo "set CADDY_DNS_PROVIDER, e.g. cloudflare" >&2; exit 1; } \
 && { test -n "$CADDY_DNS_VERSION" || { echo "set CADDY_DNS_VERSION to the module's release tag, e.g. v0.2.4" >&2; exit 1; }; } \
 && xcaddy build --with "github.com/caddy-dns/${CADDY_DNS_PROVIDER}@${CADDY_DNS_VERSION}"

FROM caddy:2.11.9@sha256:ba5419d52b77fc3e52d78418342ed27f009d9d36dbae790d12a5dfbbde1b4ab7
COPY --from=build /usr/bin/caddy /usr/bin/caddy
