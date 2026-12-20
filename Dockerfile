# build
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY server ./server
RUN CGO_ENABLED=0 go build -tags nodynamic -o /out/rahoff ./server

# run
FROM gcr.io/distroless/static-debian12
COPY --from=build /out/rahoff /rahoff
ENV ADDR=:80
EXPOSE 80
USER nonroot:nonroot
ENTRYPOINT ["/rahoff"]
