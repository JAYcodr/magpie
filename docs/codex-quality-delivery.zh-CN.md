# Codex 核验版交付与回滚

基线为 4c654dd8bdb692d871389499928b6fce2a650e8c，实施前快进到任务书 a1d4a2e2792dee5842eec643fe9615b6e8c87911。分支 codex/quality-guard，仅在 JAYcodr/magpie。使用同一进程里的 Magpie 网关、清单、路由、签名、存储和本地核验面板。未替换系统里的 Magpie，普通二进制不自动启用此模式。

## 使用预编译包

macOS Apple Silicon，本地终端进入解压后的 delivery 目录。启动脚本会清空继承的环境，重设 HOME、CODEX_HOME、XDG_CONFIG_HOME、临时目录并关闭钥匙串访问。演示另关闭账号发现。进程使用随机回环端口，无服务注册。不要将可执行文件安装到现有程序目录。

```sh
./start.sh --demo
```

打开终端打印的本地链接。链接片段是本次启动的管理凭据，不要分享。勾选两条 demo 来源，选择 gpt-5.6-sol 作为请求模型和预期型号，开启保护并保存。预算最多 6 次。第一个来源的第二题返回 529，另一个正常，共 5 次。点隔离项的「复检」，再发 3 次。通过时仍只有 1 个合格来源。点「人工恢复」后有 2 个。演示每次使用新目录，复测重启持久性请用固定测试配置或 TestQualityBreaker。Ctrl+C 结束本实例。

![应用内 529 通知](quality-evidence/guard-529.png)

![人工恢复后](quality-evidence/guard-restored.png)

截图取自本机假服务的浏览器联调。首轮隔离时第二项尚未通过，因此当时通知剩余 0。随后第二项通过，页面为 1。后续版本调整了中断时间与失效批次提示。系统通知通过 macOS osascript 或 Linux notify-send 请求，系统拒绝时面板仍保留横幅和事件。未验证 macOS 通知中心实际投递，截图只证明应用内显示。

## 固定测试配置

仅在隔离环境使用获准的测试账号。离线导入与启动是两个命令，导入时先停掉该测试实例。此前已经启用的全选策略会在下次启动时检测新增项，产生真实上游调用。首次保护默认关闭。

```sh
./start.sh --import gpt-5.6-sol < /absolute/path/to/authorized-sub2api.json
./start.sh --profile
```

只取 Sub2API 的 OpenAI OAuth 账号，调用 Magpie 的 ImportCodexAccessOnly，去除刷新令牌，不做刷新。过期后重新导入。导入参数为明确的请求模型，写入本测试配置的候选清单，不证明该型号存在。面板另选预期型号。第三方使用测试目录中原生 Magpie 配置的 OpenAI 兼容 Chat / Responses Bearer 密钥，需有可枚举模型清单。插件、远端 Magpie、非 Codex 订阅及其他鉴权方式未支持。

固定目录为 test-profile/.config/magpie。控制面板仅在本机访问。客户端使用本次链接的协议、主机和端口加 /v1，Bearer 取固定目录里的 client.key，每次启动更新。业务令牌不能管理面板。请求模型填 codex/gpt-5.6-sol 或明确的 provider/model。只给授权的测试客户端设置，勿改主力配置。保护开启后该监听器所有推理请求按一个请求模型和一个预期型号的策略检查，仅 HTTP /v1/responses 和 /v1/chat/completions，另提供 /v1/models。原生后端直通、WebSocket、Realtime、图像、MCP 等入口不在该监听器开放。未覆盖其他进程、直接访问上游、其他网关或客户端自行重试。不要给受保护任务配置直连备选。屏蔽策略不能撤回已发出的文本或已执行工具。

## 数据与判定

使用 [Dubias Go SDK v0.3.0](https://github.com/Ikaleio/dubias/tree/c8bf37e31ed0969fd53d214616954ab22fd6c92c/sdk/go)，Go 校验和在 go.sum。固定 [参考数据和留出集](https://github.com/Ikaleio/dubias/tree/99c77bca4a9e07c9d17b9f3e44fd0c274e3356b7)，built_at 为 2026-12-17T10:18:43.421Z。SDK 使用编入模块的 rerank.wasm 和检测器内的参数与校准，未下载其他评分服务。代码及数据采用该提交根目录 MIT 声明，未发现单独的数据许可声明。保留 Dubias、wazero 和 compress 许可。SHA-256 如下。

| 文件 | SHA-256 |
|---|---|
| unified_bank.json | 866ae73584299f1a443399d70ca410a9c3590057a14ee642aa1625f0ae15ed89 |
| shared_detector.bin | a209ffa4f8b88620c884bbb3ae4494308b2a81d95996672f034413cb759ebf0f |
| holdout/samples.jsonl | 8f7a45d9eec4506657eec62729df32055f7926268ed589804d55e7cd46aaa9a3 |

日常评分只读本地绝对路径。独立执行下列更新步骤只拉取固定版本。全部校验通过后原子更换 active 文件，重启生效，旧目录保留。换版本前要重新审核许可、更新代码中的散列、版本和通过清单，并重做留出测试。

```sh
./update-detector.sh "$PWD/bank"
```

每次为单一目标生成 3 道不同挑战。单题最多 90 秒，串行，禁止重放和重定向。仅最终助手文本进入严格评分。仅三题有效、scored、reference_calibrated、概率在 [0.95,1] 且候选精确匹配才通过。高分不符隔离，其他异常暂停。没有预设等价项。复检合格还须人工恢复。模型切换后须重新核验。数据损坏在加载时检查，运行中使用已验证的内存副本。

静态留出测试复用了项目公开的已标注样本，每个型号取 group-1 和 group-2 各前三条 accepted 回答。gpt-5.5、gpt-5.6-sol、gpt-5.6-terra、gpt-6-luna、gpt-6.1-terra、gpt-6.2-astra、gpt-6.3-astra 共 14 组正例，另以同两组 gpt-5.6-luna 对每项做反例，14 次反例判断。共 16 组不同样本，48 份回答，28 次策略判断，误放 0，误停 0，无法判断 0。本次本地复算外部请求 0，模型调用费用 0。反例被复用，不能当作 14 组独立反例。筛选策略与评估使用同一留出集，不代表供应商环境中的错误率。

探索中两组 gpt-6.1-sol 高分误判为 gpt-6-astra，因此两者均未纳入自动放行。gpt-5.4、gpt-6-sol 等也有低分或不符。未覆盖的型号显示覆盖不足。与 ModelDial 网页的区别是只运行主排名，不运行 ModelTrace，不将密钥交给网站。未做网站逐条比较，也没有真实供应商的独立正反真值。两个疑似受限账号只做离线格式和区分性检查，未登录或探测。不能据此判断是否受限或断言模型身份。

## 测试、执行器与回滚

以 Go 1.26.8 在仓库根目录构建。保持测试 HOME 与用户配置分离。以下示例在空目录生成独立包。

```sh
set -eu
dest=$(mktemp -d)
export GOPATH="$(go env GOPATH)" GOMODCACHE="$(go env GOMODCACHE)" GOCACHE="$(go env GOCACHE)"
export HOME="$(mktemp -d)"
export XDG_CONFIG_HOME="$HOME/.config" CODEX_HOME="$HOME/.codex" MAGPIE_NO_KEYCHAIN=1
cp cmd/magpie-guard/start.sh cmd/magpie-guard/run-protected.py internal/fingerprint/*LICENSE internal/fingerprint/update-detector.sh LICENSE THIRD_PARTY_NOTICES "$dest/"
"$dest/update-detector.sh" "$dest/bank"
dir=$(cat "$dest/bank/active")
go build -trimpath -o "$dest/magpie-guard" ./cmd/magpie-guard
go test -race ./internal/fingerprint -args -quality-data="$dir"
go test -race ./internal/gateway -run 'TestQuality|TestAccountPinned|TestAccountsList' -args -quality-data="$dir"
go vet ./cmd/magpie-guard ./internal/fingerprint ./internal/gateway ./internal/provider
echo "$dest"
```

预编译包使用 bank/pinned，源码更新脚本使用 bank/active 指向的目录。测试证据见 [验收记录](quality-evidence/results.md)。不提供 -quality-data 时涉及固定数据的测试会跳过。

macOS 写入限制执行器只用于干净的 detached worktree。状态库路径必须位于该树之外，进程需要 Python 3 和 /usr/bin/sandbox-exec。以下命令从已准备好的测试 worktree 启动前台任务。

```sh
python3 run-protected.py "$PWD/test-profile/.config/magpie/quality.json" /absolute/path/to/worktree /bin/sh -c 'echo review >> example.txt'
```

仅允许写入 worktree，禁写其 .git，禁止读取状态库目录。每 100 毫秒检查可用状态及全局停止信号。任一账号隔离都会保守地终止该执行器托管的前台进程组，其他账号在网关仍可用。状态异常退出，保留 git diff 和未跟踪文件。不自动合并。不提供网络、任意文件读取、脱离进程组或其他应用的全面沙箱。它不能接管已启动的 Codex、IDE 或工具。macOS sandbox-exec 已弃用，其他系统未实测。

回滚先停止受保护客户端和执行器，再 Ctrl+C 停止本测试进程。保留整个独立配置目录，特别是 quality.json、quality.json.initialized、quality.json.stop 和登录配置。不要删除隔离数据或恢复旧的通过快照。数据回退应同时使用匹配旧散列的程序与数据，复检后人工恢复。需要撤回代码时在 Fork 上另建回滚分支，基线 a1d4a2e 不包含防护，不要让受保护任务在该版本运行。主力 Magpie 无需重启或替换。
