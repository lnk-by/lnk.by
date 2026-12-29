FROM golang:1.27.5

WORKDIR /app

COPY . .
COPY ./ui /app/ui
COPY ./landingpages /app/landingpages

RUN go mod download
RUN go build -o /bin/server ./server

# GeoIP database (docs/SETUP.md, "GeoIP database"): GEO=none (default) bundles nothing; GEO=city or GEO=country
# bundles DB-IP Lite (CC BY 4.0, redistributable with attribution). MaxMind GeoLite2 is never bundled: its EULA
# forbids redistribution. With your own licence key, put it in the /app/geoip volume instead:
#   docker compose run --rm -e MAXMIND_LICENSE_KEY server scripts/geoip-download.sh --dir /app/geoip
# The server looks in GEOIP_DIR and picks up a new file while running (GEOIP_RELOAD, default 5m).
ARG GEO=none
RUN case "$GEO" in \
      none) mkdir -p /app/geoip ;; \
      city|country) scripts/geoip-download.sh --source dbip --edition "$GEO" --dir /app/geoip ;; \
      *) echo "GEO must be none, city or country" >&2; exit 1 ;; \
    esac
ENV GEOIP_DIR=/app/geoip

EXPOSE 8080

CMD ["./server"]
