.DEFAULT_GOAL := help
IMAGE := plandillo:local
NAME  := plandillo

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: help install web build cli desktop desktop-check test test-postgres lint typecheck knip i18n check release-rehearsal dev-api dev-web image rebuild stop logs clean

help: ## список целей
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-10s %s\n", $$1, $$2}'

install: ## зависимости фронта (bun install --frozen-lockfile)
	cd web && bun install --frozen-lockfile

web: ## фронт: tsc + vite build -> internal/web/dist
	cd web && bun run build

build: web ## бинарь bin/plandillo с вшитым UI
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/plandillo ./cmd/plandillo

cli: ## bin/plandillo-cli: инструменты доски из shell, без сервера и UI
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/plandillo-cli ./cmd/plandillo-cli

desktop: web ## bin/Plandillo.app: desktop-приложение (Wails, cgo) с ad-hoc подписью; VERSION=… задаёт версию
	CGO_ENABLED=1 go build -tags desktop,production -trimpath -ldflags="-s -w -X plandillo/internal/service.Version=$(VERSION)" -o bin/plandillo-desktop ./cmd/plandillo-desktop
	desktop/darwin/bundle.sh bin/plandillo-desktop $(VERSION)

desktop-check: ## go vet desktop-приложения (тег desktop, без сборки UI)
	go vet -tags desktop ./cmd/plandillo-desktop ./internal/desktop

test: ## тесты бэкенда (HTTP-тесты открывают порт на localhost)
	go test ./...

test-postgres: ## тесты с PostgreSQL (нужен PLANDILLO_TEST_POSTGRES_DSN, отдельный тестовый сервер)
	@test -n "$$PLANDILLO_TEST_POSTGRES_DSN" || (echo "Set PLANDILLO_TEST_POSTGRES_DSN to a disposable PostgreSQL server (role needs CREATEDB)"; exit 1)
	go test ./...

lint: ## golangci-lint с настройками по умолчанию (в check не входит)
	golangci-lint run ./...

typecheck: ## tsc --noEmit
	cd web && bun run typecheck

knip: ## неиспользуемый код и зависимости фронта
	cd web && bun run knip

i18n: ## у каждой русской строки фронта есть английский и украинский перевод
	cd web && bun run i18n

check: typecheck knip i18n test ## все проверки

# CONFIG=path/to/.goreleaser.yaml проверяет другую конфигурацию (например, старую версию из git show).
release-rehearsal: ## goreleaser release для rc- и стабильного тега против фейкового GitHub API, без публикации
	scripts/release-rehearsal.sh $(CONFIG)

dev-api: ## бэкенд на :7777 с отдельной dev-базой
	PLANDILLO_DB=./data/dev.db PLANDILLO_BACKUP_DIR=./data/backups go run ./cmd/plandillo

dev-web: ## Vite с hot reload (проксирует /api на :7777)
	cd web && bun run dev

.env:
	umask 077 && cp .env.example .env

image: ## собрать docker-образ plandillo:local
	docker build -t $(IMAGE) .

# Сначала собирается образ, и только потом удаляется старый контейнер: если сборка упала, старый продолжает работать.
rebuild: .env image ## пересобрать образ и пересоздать контейнер (данные в ./data остаются)
	-docker rm -f $(NAME)
	mkdir -p -m 700 data
	docker run -d --name $(NAME) --user "$$(id -u):$$(id -g)" --env-file .env -p 127.0.0.1:7777:7777 -v $(CURDIR)/data:/data --restart unless-stopped $(IMAGE)

stop: ## остановить и удалить контейнер
	docker rm -f $(NAME)

logs: ## логи контейнера (Ctrl+C - выйти)
	docker logs -f $(NAME)

clean: ## удалить bin/ и собранный фронт (.gitkeep остаётся)
	rm -rf bin
	find internal/web/dist -mindepth 1 ! -name .gitkeep -delete
