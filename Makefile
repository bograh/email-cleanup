TAILWIND_VERSION ?= v4.1.11
TAILWIND_PLATFORM ?= linux-x64
TAILWIND := bin/tailwindcss

.PHONY: build generate css test run

build: generate css
	go build -o email-cleanup ./cmd/email-cleanup

generate:
	templ generate

$(TAILWIND):
	mkdir -p bin
	curl -sSL -o $(TAILWIND) https://github.com/tailwindlabs/tailwindcss/releases/download/$(TAILWIND_VERSION)/tailwindcss-$(TAILWIND_PLATFORM)
	chmod +x $(TAILWIND)

css: $(TAILWIND)
	$(TAILWIND) -i internal/web/styles/input.css -o internal/web/static/app.css --minify

test: generate
	go test ./...

run: build
	./email-cleanup serve
