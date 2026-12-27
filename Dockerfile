FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /bot ./cmd/bot && CGO_ENABLED=0 go build -trimpath -o /pin ./cmd/pin

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates python3 libheif-examples sqlite3 tesseract-ocr tesseract-ocr-rus python3-docx python3-openpyxl python3-venv python3-reportlab fonts-dejavu-core && rm -rf /var/lib/apt/lists/* && python3 -m venv --system-site-packages /opt/venv && /opt/venv/bin/pip install --no-cache-dir python-pptx==1.0.2
ENV HOME=/home/bot PATH="/opt/venv/bin:$PATH"
COPY --from=build /bot /usr/local/bin/bot
COPY --from=build /pin /usr/local/bin/pin
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/bot"]
