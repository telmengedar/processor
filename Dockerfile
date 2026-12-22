# syntax=docker/dockerfile:1

FROM golang:1.27 AS build

WORKDIR /src
COPY . .

ARG TARGETARCH
ARG PROCESSOR_BUILD
ENV CGO_ENABLED=0 \
    GOOS=linux

RUN test -n "${PROCESSOR_BUILD}" || { echo "PROCESSOR_BUILD is required: docker build --build-arg PROCESSOR_BUILD=<git commit> ..." >&2; exit 1; }

RUN GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w -X main.build=${PROCESSOR_BUILD}" -o /out/processor ./cmd/processor

RUN mkdir -p /out/workspace && chown 65532:65532 /out/workspace

FROM python:3.12.15-slim-trixie@sha256:a6e34c598f2467ed0e9a8d349809fcd8b5c603269512df273a0bb1784edc11b1 AS workflow-runtime
RUN apt-get update && apt-get install -y --no-install-recommends libseccomp2=2.6.0-2 && rm -rf /var/lib/apt/lists/*
COPY scripts/package_workflow_runtime.py /package_workflow_runtime.py
RUN python3 -I /package_workflow_runtime.py

FROM gcr.io/distroless/static-debian12:nonroot AS final

ENV PROCESSOR_HTTP_ADDR=0.0.0.0:8080

EXPOSE 8080

COPY --from=workflow-runtime /runtime-root/ /
COPY --from=build /out/processor /processor
COPY --from=build --chown=65532:65532 /out/workspace /data/workspace

VOLUME ["/data/workspace"]

ENTRYPOINT ["/processor"]
