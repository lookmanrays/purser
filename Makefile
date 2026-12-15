FUZZ_TIME ?= 30s

.PHONY: check test fuzz bench briefcheck

check:
	go build ./...
	go vet ./...
	golangci-lint run
	go run ./tools/contractcheck
	go test -race -timeout 30m -coverprofile=.coverage.out ./...
	go run ./tools/covercheck --coverprofile=.coverage.out

test:
	go test ./...

fuzz:
	go run ./tools/covercheck fuzz-targets -run -fuzztime $(FUZZ_TIME) .

bench:
	go test -run '^$$' -bench . -benchmem -count 5 ./... > .bench.out
	go run ./tools/benchcheck --bench .bench.out --source .

briefcheck:
	go run ./tools/briefcheck $(if $(ID),--id $(ID),)

red:
	go run ./tools/briefcheck red $(if $(ID),--id $(ID),)
