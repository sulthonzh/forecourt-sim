FROM golang:1.27-bookworm AS build
WORKDIR /src
# VERSION is the product version the release train stamps in: the
# tag without its leading v. Unstamped builds (compose up --build)
# report dev.
ARG VERSION=dev
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/sulthonzh/forecourt-sim/internal/version.Value=${VERSION}" -o /out/forecourt-sim ./cmd/forecourt-sim \
    && mkdir -p /out/data && chown -R 65534:65534 /out

FROM scratch
COPY --from=build /out/forecourt-sim /forecourt-sim
COPY --from=build --chown=65534:65534 /out/data /data
USER 65534:65534
ENTRYPOINT ["/forecourt-sim"]
# The image default is the safe shape for a bare `docker run`: the
# unauthenticated control plane binds the container loopback and no
# scenario runs. The compose front door deliberately overrides the
# command (compose.yaml): in-container 0.0.0.0 listeners whose ports
# publish host-side on 127.0.0.1 only, and the scenario comes from
# the FORECOURT_SIM_SCENARIO opt-in.
CMD ["station", "--fcc-addr", "0.0.0.0:17001", "--dispenser-addr", "0.0.0.0:17010", "--payment-addr", "0.0.0.0:17020", "--printer-addr", "0.0.0.0:17030", "--control-addr", "127.0.0.1:17100", "--record", "/data/transcript.ndjson", "--data", "/data"]
