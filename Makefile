.PHONY: fmt test vet build clean

fmt:
	gofmt -w main.go internal/provider/*.go

test:
	go test ./...

vet:
	go vet ./...

build:
	mkdir -p build
	go build -ldflags="-X main.version=dev" -o build/terraform-provider-postgres-record .

clean:
	rm -rf build
