# Calidad de ms13 en local. Lo mismo corre en GitHub Actions en los PR hacia main
# (.github/workflows/calidad.yml). Requiere Go 1.25 o superior.
#   make calidad       go build + go vet + staticcheck + golangci-lint + pruebas (cobertura >= 80 %)
#   make integracion   levanta db04, db05 e inf02 en contenedores temporales, un JWKS de prueba
#                      y ms13, y corre la colección Postman (requiere Docker, Python 3 y npx)
#   make local         levanta ms13 en local sin dependencias (/salud las muestra sin configurar)

STATICCHECK   ?= honnef.co/go/tools/cmd/staticcheck@v0.7.0
GOLANGCI_LINT ?= github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.0
COBERTURA_MIN ?= 80
PUERTO        ?= 8113
# Puertos y nombres de los contenedores temporales de `make integracion`.
IT_DB04       ?= 16379
IT_DB05       ?= 16380
IT_INF02      ?= 15673
IT_JWKS       ?= 18101
IT_CONTENEDORES = ms13-it-db04 ms13-it-db05 ms13-it-inf02

.PHONY: calidad build vet staticcheck lint pruebas integracion local

calidad: build vet staticcheck lint pruebas

build:
	go build ./...

vet:
	go vet ./...

staticcheck:
	go run $(STATICCHECK) ./...

lint:
	go run $(GOLANGCI_LINT) run ./...

pruebas:
	go test -race -coverpkg=./... -coverprofile=cobertura.out ./...
	@go tool cover -func=cobertura.out | awk -v min=$(COBERTURA_MIN) \
		'/^total:/ { sub("%", "", $$3); printf "Cobertura total: %s %% (mínimo %s %%)\n", $$3, min; if ($$3+0 < min) exit 1 }'

local:
	PUERTO=$(PUERTO) go run ./cmd/servidor

integracion:
	@go build -o bin/servidor ./cmd/servidor
	@docker run -d --rm --name ms13-it-db04 -p 127.0.0.1:$(IT_DB04):6379 redis:7-alpine > /dev/null
	@docker run -d --rm --name ms13-it-db05 -p 127.0.0.1:$(IT_DB05):6379 redis:7-alpine > /dev/null
	@docker run -d --rm --name ms13-it-inf02 -p 127.0.0.1:$(IT_INF02):5672 -e RABBITMQ_DEFAULT_USER=ms13 \
		-e RABBITMQ_DEFAULT_PASS=ms13 -e RABBITMQ_DEFAULT_VHOST=/soporte rabbitmq:4-alpine > /dev/null
	@trap 'docker stop $(IT_CONTENEDORES) > /dev/null; kill $$jwks $$pid 2> /dev/null' EXIT; \
	python3 -m http.server $(IT_JWKS) --bind 127.0.0.1 -d postman/jwks-prueba > /dev/null 2>&1 & jwks=$$!; \
	for i in $$(seq 1 60); do docker exec -u rabbitmq ms13-it-inf02 rabbitmqctl -q --timeout 60 await_startup > /dev/null 2>&1 && break; sleep 1; done; \
	PUERTO=$(PUERTO) GIN_MODE=release \
	REDIS_CACHE_URL=redis://127.0.0.1:$(IT_DB04)/0 REDIS_STATE_URL=redis://127.0.0.1:$(IT_DB05)/0 \
	RABBITMQ_URL_SOPORTE=amqp://ms13:ms13@127.0.0.1:$(IT_INF02)/%2Fsoporte \
	MS01_JWKS_URL=http://127.0.0.1:$(IT_JWKS)/.well-known/jwks.json \
	./bin/servidor > bin/servidor.log 2>&1 & pid=$$!; \
	for i in $$(seq 1 30); do curl -fsS http://localhost:$(PUERTO)/salud > /dev/null 2>&1 && break; sleep 0.5; done; \
	npx -y newman run postman/ms13-gateway-tiempo-real.postman_collection.json -e postman/local.postman_environment.json \
		--env-var baseUrl=http://localhost:$(PUERTO)
