# initialize the project
init:
    mise install
    prek init

# run the harness
run *args:
    go run ./cmd/kikka {{args}}

# run tests
test:
    go test ./...

# lint all-the-things
lint:
    pre-commit run --all-files
