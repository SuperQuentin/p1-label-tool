# Serveur de file d'etiquettes P1 (cmd/p1server) : un binaire statique, image distroless.
#   docker build -t p1server .
FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/p1server ./cmd/p1server
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/p1server ./cmd/p1server \
 && mkdir /out/data

FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/p1server /p1server
# /data appartient a l'utilisateur nonroot (65532) : base SQLite et certificats.
COPY --from=build --chown=65532:65532 /out/data /data
ENV P1_DATA_DIR=/data
VOLUME /data
# 8080 : HTTP derriere un reverse proxy. 443 + 80 : HTTPS direct si P1_DOMAIN est defini.
EXPOSE 8080 443 80
USER nonroot:nonroot
ENTRYPOINT ["/p1server"]
