FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod *.go ./
COPY static ./static
RUN CGO_ENABLED=0 go build -o /out/via54-helm .

FROM alpine:3.20
WORKDIR /app
COPY --from=build /out/via54-helm /usr/local/bin/via54-helm
EXPOSE 8100
CMD ["via54-helm", "-host", "0.0.0.0", "-port", "8100", "-data-dir", "/data/hub"]
