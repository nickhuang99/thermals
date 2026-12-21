.PHONY: build test clean

build:
	go build -o thermals .

test:
	go test ./...

clean:
	rm -f thermals
