#当前目录
CURRENT_DIR := $(shell pwd)

#######################参数#######################
#获取分支名 默认dev分支
ifeq ($(B),)
    A := $(info 缺少分支参数B. 不更新代码, 如果更新代码后编译请使用"make B=分支名字")
else
    A := $(info 本次编译分支为 $(B), 即将更新代码)
    A := $(shell cd .. && git checkout $(B) && git pull --rebase -f && cd $(CURRENT_DIR))
    A := $(info 代码更新完成)
endif

#######################版本#######################
#代码版本
BRANCH := $(shell git rev-parse --abbrev-ref HEAD)
BUILD_TIME := $(shell date "+%F %T")
COMMIT_SHA1 := $(shell git rev-parse HEAD)
COMMIT_TIME := $(shell git log -1 --format="%ci")
COMMIT_LOG := $(shell git log -1 --format="%s")

#编译参数
BUILD_LDFLAG="-X 'grain_game/version.BuildTime=${BUILD_TIME}' -X 'grain_game/version.CommitID=${COMMIT_SHA1}' -X 'grain_game/version.CommitTime=${COMMIT_TIME}' -X 'grain_game/version.Branch=${BRANCH}' "
BUILD_FLAGS=-ldflags $(BUILD_LDFLAG)
BUILD_CMD=go build $(BUILD_FLAGS)

all: auth gate game world housing social match trade admin

version:
	@echo "CURRENT_DIR:$(CURRENT_DIR)"
	@echo "BRANCH:$(BRANCH)"
	@echo "COMMIT_SHA1:$(COMMIT_SHA1)"
	@echo "COMMIT_TIME:$(COMMIT_TIME)"
	@echo "COMMIT_LOG:$(COMMIT_LOG)"
	@echo "BUILD_TIME:$(BUILD_TIME)"

auth: version
	$(BUILD_CMD) -o ./bin/auth apps/auth/cmd/main.go

gate: version
	$(BUILD_CMD) -o ./bin/gate apps/gate/cmd/main.go

game: version
	$(BUILD_CMD) -o ./bin/game apps/game/cmd/main.go

world: version
	$(BUILD_CMD) -o ./bin/world apps/world/cmd/main.go

housing: version
	$(BUILD_CMD) -o ./bin/housing apps/housing/cmd/main.go

social: version
	$(BUILD_CMD) -o ./bin/social apps/social/cmd/main.go

match: version
	$(BUILD_CMD) -o ./bin/match apps/match/cmd/main.go

trade: version
	$(BUILD_CMD) -o ./bin/trade apps/trade/cmd/main.go

admin-ui:
	cd web/admin && npm install && npm run build

admin: version
	$(BUILD_CMD) -o ./bin/admin apps/admin/cmd/main.go

clean:
	cd bin && ./run.sh clean

auto:
ifdef T
	@echo $(shell echo "本次为单进程更新:$(T)")
	cd bin && ./run.sh stop $(T) && cd .. && make $(T) && cd bin && ./run.sh restart $(T)
else
	@echo $(shell echo "本次为全进程更新")
	cd bin && ./run.sh stop && ./run.sh clean && cd .. && make all && cd bin && ./run.sh restart
endif

PROTOC_INCLUDE ?= /usr/local/include
proto: version
	rm -f ./proto/gen/inner/*.pb.go ./proto/gen/ret/*.pb.go ./proto/gen/ret/rpc_id.gen.go
	protoc -I=./proto/file -I=$(PROTOC_INCLUDE) --go_out=paths=source_relative:./proto/gen ./proto/file/ret/*.proto
	protoc -I=./proto/file -I=$(PROTOC_INCLUDE) --go_out=paths=source_relative:./proto/gen ./proto/file/inner/*.proto
	protoc -I=./proto/file -I=$(PROTOC_INCLUDE) --include_imports --descriptor_set_out=/tmp/grain_game_ret.pb ./proto/file/ret/*.proto
	go run ./tools/rpcgen -desc=/tmp/grain_game_ret.pb -out-ret-id=./proto/gen/ret/rpc_id.gen.go -out-meta=./apps/shared/rpcmeta/routes.gen.go -out-services=./apps/shared/rpcx/services.gen.go -out-gd=./client/rpc_ids.gen.gd
	rm -f /tmp/grain_game_ret.pb

GSGEN_TOOLS ?= go tool gsgen_tools
model:version
	$(GSGEN_TOOLS) -d="$(CURRENT_DIR)/apps/game/internal/player_model" -f=".model.go" -s -b
	$(GSGEN_TOOLS) -d="$(CURRENT_DIR)/apps/housing/internal/housing_model" -f=".model.go" -s -b
	$(GSGEN_TOOLS) -d="$(CURRENT_DIR)/apps/trade/internal/trade_model" -f=".model.go" -s -b
	$(GSGEN_TOOLS) -d="$(CURRENT_DIR)/apps/social/internal/social_model" -f=".model.go" -s -b
	go test ./apps/game/internal -run '^(TestNestedDirtyPaths|TestAbsentChildren)$$'
	go test ./apps/game/internal/player_model ./apps/housing/internal/housing_model ./apps/trade/internal/trade_model ./apps/social/internal/social_model

IgnoreTableRef := "time.Time"
table:version
	$(GSGEN_TOOLS) -d="$(CURRENT_DIR)/apps/shared/table/" -f="_table.go" -i=$(IgnoreTableRef)

IgnoreConfigRef := ""
config:version
	$(GSGEN_TOOLS) -d="$(CURRENT_DIR)/apps/shared/config/" -f=".conf.go" -i=$(IgnoreConfigRef)

.PHONY: proto table model config admin-ui
