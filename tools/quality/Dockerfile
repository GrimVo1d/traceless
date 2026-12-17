FROM golang:1.27.3
RUN go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
WORKDIR /src
COPY lint.yml /etc/traceless-lint.yml
ENTRYPOINT ["golangci-lint", "run", "--config=/etc/traceless-lint.yml", "--modules-download-mode=vendor"]
