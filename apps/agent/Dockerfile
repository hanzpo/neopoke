# Build context is the repo root (see deploy/docker-compose.yml).
FROM golang:1.27.1 AS build
WORKDIR /src
COPY apps/agent/go.mod apps/agent/go.sum ./
RUN go mod download
COPY apps/agent .
ARG GIT_SHA=unknown
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-X main.sha=$GIT_SHA" -o /out/neopoke ./cmd/neopoke

FROM gcr.io/distroless/static-debian12:nonroot AS runtime
ARG GIT_SHA=unknown
ENV GIT_SHA=$GIT_SHA
COPY --from=build /out/neopoke /neopoke
EXPOSE 3000
CMD ["/neopoke", "placeholder"]
