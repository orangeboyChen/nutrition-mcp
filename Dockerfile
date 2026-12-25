FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /nutrition-mcp ./cmd/nutrition-mcp

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /nutrition-mcp /nutrition-mcp
USER 65532:65532
ENV LISTEN_ADDR=:8080
EXPOSE 8080
ENTRYPOINT ["/nutrition-mcp"]
