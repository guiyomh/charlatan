# Image built by GoReleaser (dockers_v2) from the binaries it has already
# compiled: no Go toolchain here. Distroless static gives CA certificates
# (TLS to databases), time zones and a non-root user, around a static binary.
FROM gcr.io/distroless/static-debian12:nonroot
ARG TARGETPLATFORM
COPY $TARGETPLATFORM/charlatan /usr/bin/charlatan
# Mount your fixtures here: docker run -v "$PWD:/work" … load fixtures/
WORKDIR /work
ENTRYPOINT ["/usr/bin/charlatan"]
