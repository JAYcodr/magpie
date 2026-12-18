# Codex 核验二期 · 隔离验收记录

2026-12-19，macOS arm64，Go 1.26.8。开发分支 codex/quality-guard，基线 c2604eb2725b351164e1b8ba6b5adc9fc345f2fe。独立 HOME、本地合成上游、离线 Dubias Go v0.3.0，参考库 2026-12-17T10:18:43.421Z。未使用个人在线账号。

## 面板和调用量

[隔离及证据](periodic.png) · [人工恢复后](restored.png) · [浏览器实际导出的 JSONL](timeline.jsonl)

一次 Chrome 演示开启周期核验和保护，两个合成来源首次各发 2、3 题。第一个来源第 2 题收到真实 HTTP 529，未发第 3 题。人工复检发 3 题，复检通过仍待确认。点击人工恢复后合格来源从 1 增至 2。共 8 次探针，7 次 HTTP 200、1 次 HTTP 529、0 次实际重试。12 条记录还包含 3 个批次和 1 次恢复。过滤和下载不发探针。JSONL 检查了完整来源 ID、管理凭据、客户端密钥、本机摘要密钥、正文和地址。独立的 test-demo.py 每轮另发 1 次本地业务请求，校验 200 和管理权限隔离。两种演示均未等满首个周期。

## 各阶段复现

| 阶段 | 故意破坏后的结果 | 正常实现 |
| --- | --- | --- |
| A | 临时 Go overlay 让 audit 直接返回，TestQualityAuditCreated 找不到文件 | 重启后能查 503、阻止一次重放和另一请求的 200。保留 62 条，模拟 31 天后清理。审计写失败仍隔离。重试窗口边界和合成 529 不误隔离 |
| B | 跳过 current 到期检查，TestQualityDeadline 报 expired or undated pass | 两个合成 Codex 工作区各 3 题后，假时钟推进 23 小时 49 分仍各 3 题，进入提前窗口后各 6 题。到期拒绝、回拨、预算不足、第二题 529 和旧库升级通过 |
| C | 强制所有高分不符报告变化，TestQualityComparison 的 A、B、route 均失败 | 缺基线或跨配置只报不符，同条件合格后变为 Luna 才报变化。低分暂停且保留合格基线 |
| D | 旧状态只有 Schema 1 和隔离项 | 默认周期关闭，旧隔离保留。停止演示后复制并还原独立目录，逐文件 SHA-256 一致，SQLite 只读 integrity_check 为 ok，12 条记录可读 |

覆盖 23 个网关顶层用例和 3 个指纹顶层用例，均通过竞态检测。go vet、构建、脚本演示和 Chrome 操作通过。执行器独立检查了 1 小时、恰好 24 小时、25 小时及未来时间的资格。macOS 有原有 API 弃用及重复链接 objc 警告。

## 证据边界

- **同渠道已知健康对照**仍缺失。无法核实渠道差异、供应商内部重试、模型替换时间及原因。
- **公开留出集**共 7 个预期策略、28 次三题组判定。Astra 6.3 正例分别 0.997598、0.972960，通过。Luna 反例分别 0.999999、0.999995，隔离。各策略重复使用相同两组 Luna，不能据此估计线上误判率。
- **历史 A、B**仅输入脱敏评分摘要和 3 次 200 的计数。闭集分数约 0.999990、0.999997。均缺可比前测，仅判不符。未重新评分原回答，未将样本用作训练或校准。
- **合成用例**验证本机策略与事件链。网关记录签名后进入发送路径的尝试，无法证明对方收包。客户端 HTTP 和已输出标志取自网关处理状态，无法证明客户端已消费。重试告警窗口按进程统计，重启后历史仍可查询。未实测系统通知中心拒绝或投递、真实休眠、Linux、Windows、整仓全量套件和大型审计库压力。没有让一期程序写入二期库。

## 复测

在仓库根目录预先指定绝对路径 BANK 和已准备好的 Go 缓存，使用临时 HOME。PACKAGE 指向独立解压目录。

```sh
export GOPATH="$(go env GOPATH)" GOCACHE="$(go env GOCACHE)" GOMODCACHE="$(go env GOMODCACHE)"
export HOME="$(mktemp -d)" GOPROXY=off
go test -race -gcflags='github.com/yetone/magpie/internal/gateway=-N -l -dwarf=false' ./internal/gateway -run '^TestQuality' -count=1 -quality-data "$BANK"
go test -race ./internal/fingerprint -quality-data "$BANK"
go vet ./cmd/magpie-guard ./internal/gateway ./internal/fingerprint
go build -trimpath -o "$HOME/magpie-guard" ./cmd/magpie-guard
python3 cmd/magpie-guard/test-demo.py "$PACKAGE"
```

## 回滚

先停受保护客户端、执行器和独立网关。完整备份隔离目录，包含 quality.json、.initialized 目录、.stop、.local、.audit 和可能存在的 SQLite 旁文件以及配置。备份含私密资料，不要作为验收证据分享。保留原目录，只在副本验证。旧程序不执行二期有效期和预算规则，兼容性未确认时应保持停用。不要覆盖隔离记录、删除未完成标记或自动恢复账号。
