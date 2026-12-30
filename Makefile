# checkdiff — make targets (Blood implementation)
#
#   make build   compile a native release ./bin/checkdiff
#   make linux   cross-compile static Linux x86-64 ./bin/checkdiff
#   make run     run the daemon in the foreground
#   make assets  regenerate src/assets.blood from web/
#   make check   Blood typecheck
#   make test    Blood tests
#   make lint    Blood lint
#   make clean   remove ./bin
#
# Override BLOOD=/path/to/blood if Blood is not at ~/.local/blood/blood.

BIN_DIR   := $(CURDIR)/bin
BINARY    := $(BIN_DIR)/checkdiff
SRC_DIR   := $(CURDIR)/src
BLOOD     ?= $(HOME)/.local/blood/blood
CONFIG    := $(HOME)/.config/checkdiff/config.toml
STATE     := $(HOME)/.local/share/checkdiff/state.json

.PHONY: build linux run assets check test lint clean

build:
	@mkdir -p $(BIN_DIR)
	cd $(SRC_DIR) && "$(BLOOD)" build --release --opt s --lto full -o "$(BINARY)"
	@echo "built $(BINARY)"

linux:
	@mkdir -p $(BIN_DIR)
	./scripts/build-linux.sh "$(BINARY)"

run: build
	$(BINARY) -config $(CONFIG) -state $(STATE) -v

assets:
	python3 scripts/gen_assets.py

check:
	cd $(SRC_DIR) && "$(BLOOD)" check

test:
	cd $(SRC_DIR) && "$(BLOOD)" test

lint:
	cd $(SRC_DIR) && "$(BLOOD)" lint

clean:
	rm -rf $(BIN_DIR)
