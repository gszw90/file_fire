.DEFAULT_GOAL := server-build
.PHONY: web-run web-build server-run server-build

OUT_DIR ?= ./bin
CONFIG ?= $(or $(wildcard config.yaml),default.config.yaml)

web-run:
	npm --prefix web run dev

web-build:
	npm --prefix web run build

server-run: web-build
	go run . -config "$(CONFIG)"

server-build: web-build
	mkdir -p "$(OUT_DIR)"
	go build -o "$(OUT_DIR)/file-fire$$(go env GOEXE)" .
