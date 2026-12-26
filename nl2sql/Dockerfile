FROM golang:1.23-alpine AS builder
WORKDIR /src

COPY go.mod ./
RUN go mod download

COPY . .
RUN go mod tidy
RUN CGO_ENABLED=0 GOOS=linux go build -o /out/nl2sql .

FROM alpine:3.20
WORKDIR /app

COPY --from=builder /out/nl2sql /app/nl2sql
COPY schema_odoo_invoices.json /app/schema_odoo_invoices.json

EXPOSE 8097
ENTRYPOINT ["/app/nl2sql"]
