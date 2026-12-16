FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /pulse .

FROM alpine:3.22
# curl: container health checks and calling the localhost-only trigger endpoint
RUN apk add --no-cache ca-certificates curl
COPY --from=build /pulse /usr/local/bin/pulse
USER nobody
EXPOSE 3001
CMD ["pulse"]
