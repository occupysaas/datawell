# Fetches Python packages for environments. It has the same Python as they do, and
# uv, but no shell. Build it from the top folder of the repository.
FROM docker.io/library/golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS program
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -trimpath -o /package-service ./cmd/packages

FROM ghcr.io/astral-sh/uv:0.14.0@sha256:63f073253f2826c7776cfd6072c08003422c4ada0ed87c7edc734ad2358f2c7f AS uv

FROM docker.io/library/golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS python
COPY --from=uv /uv /usr/local/bin/
# ../spark/Dockerfile says why _dbm goes.
RUN uv python install --install-dir /opt/python --no-bin 3.13.18 && \
    ln -s /opt/python/cpython-3.13.18-*/bin/python3.13 /opt/python/python3 && \
    rm /opt/python/cpython-3.13.18-*/lib/python3.13/lib-dynload/_dbm.*.so && \
    mkdir -p /empty /packages/env /packages/sets /packages/work && \
    chown 65532:65532 /packages/sets /packages/work

FROM gcr.io/distroless/base-debian13:nonroot@sha256:90ec1ffea069bc956aefca8e868eaf22db7126950e25fc63913c07a5c518ec75
COPY --from=uv /uv /usr/local/bin/uv
COPY --from=python /opt/python /opt/python
COPY --from=program /package-service /package-service
# A new volume begins as a copy of these. The top and env belong to root, so that
# this service can't exchange the folders that the runner makes for environments.
COPY --from=python /packages /packages
COPY --from=python --chown=nonroot:nonroot /empty /run/datawell-packages
ENTRYPOINT ["/package-service"]
