.PHONY: start build api web test logs clean

start:
	@./start.sh

build: api web

api:
	@$(MAKE) -C services/api build

web:
	@pnpm install --frozen-lockfile
	@pnpm build:web

test:
	@$(MAKE) -C services/api test
	@pnpm typecheck

logs:
	@tail -n 200 -F .run/spotify.log .run/deezer.log .run/web.log

clean:
	@rm -rf .run apps/web/dist
	@$(MAKE) -C services/api clean
