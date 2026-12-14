FROM golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
WORKDIR /src
# VERSION is the product version the release train stamps in: the
# tag without its leading v. Unstamped builds (compose up --build)
# report dev.
ARG VERSION=dev
COPY . .
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "-s -w -X github.com/sulthonzh/forecourt-sim/internal/version.Value=${VERSION}" -o /out/forecourt-sim ./cmd/forecourt-sim \
    && CGO_ENABLED=0 go build -buildvcs=false -o /out/healthcheck ./tools/healthprobe \
    && mkdir -p /out/data && chown -R 65534:65534 /out

FROM scratch
LABEL org.opencontainers.image.source=https://github.com/sulthonzh/forecourt-sim \
      org.opencontainers.image.description="Open-source simulators of fuel-station forecourt equipment: a virtual forecourt controller, dispensers and a semi-integrated payment terminal on contracts of our own design, plus an ESC/POS receipt printer and a tank gauge speaking the public command sets" \
      org.opencontainers.image.licenses=Apache-2.0
COPY --from=build /out/forecourt-sim /forecourt-sim
COPY --from=build /out/healthcheck /healthcheck
COPY --from=build --chown=65534:65534 /out/data /data
USER 65534:65534
ENTRYPOINT ["/forecourt-sim"]
# The image default is the safe shape for a bare `docker run`: the
# unauthenticated control plane binds the container loopback and no
# scenario runs. The compose front door deliberately overrides the
# command (compose.yaml): in-container 0.0.0.0 listeners whose ports
# publish host-side on 127.0.0.1 only, and the scenario comes from
# the FORECOURT_SIM_SCENARIO opt-in. The healthcheck probes the same
# control plane on the container loopback; a command that moves
# --control-addr off 17100 must override the HEALTHCHECK too.
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD ["/healthcheck"]
CMD ["station", "--fcc-addr", "0.0.0.0:17001", "--dispenser-addr", "0.0.0.0:17010", "--payment-addr", "0.0.0.0:17020", "--printer-addr", "0.0.0.0:17030", "--control-addr", "127.0.0.1:17100", "--record", "/data/transcript.ndjson", "--data", "/data"]
