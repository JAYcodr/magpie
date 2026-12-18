# 隔离测试记录

2026-12-19，macOS arm64，Go 1.26.8。临时 HOME、独立 Go 缓存、合成登录、本机回环假上游。网关 24 个顶层测试、指纹 3 个顶层测试均通过竞态检测。测试时为网关包使用 -gcflags='github.com/yetone/magpie/internal/gateway=-N -l -dwarf=false' 控制编译开销。发布程序正常优化构建。

| 验收内容 | 证据与结果 |
|---|---|
| 从清单指定目标 | TestQualityInventoryToWire 指定拒绝密钥，仅收到一次 401，健康密钥无调用 |
| 选中、新增、全量 | TestQualityAutomatic 逐阶段计数 3/0、3/3、6/6。TestQualityNewCodex 重复核对只生成一个待检批次，配置变化废弃旧批次 |
| 原生 Codex | TestQualityCodexResponses 两个合成登录经 Responses SSE 各收三题，按实际工作区头核对 |
| 529 停止及重启 | TestQualityBreaker 命中 529，A/B 调用 1/0，取消关联上下文、剩余 1，重启指定 A 计数不增，B 正常。以 Go overlay 临时禁用分发保护，测试按预期失败，返回 200，A/B 计数 1/1 |
| 并发、组和备用 | TestQualityGroupAndConcurrency 路由组首次 529，随后八个请求无新增调用。TestQualityFallback 隔离项作后备时上游计数 0 |
| 协议和分类 | TestQualityProtocol、TestQualityNonIdentityErrors、TestQualityTimeoutAndAllBlocked 正文、401、429、504、transport 截止时间分别处理，零合格、通知去重通过 |
| 流中断 | TestQualityStream 能看到 529，后续模拟工具调用未出现在客户端 |
| 自动判定与复检 | TestQualityAutomatic 第二题 529 后计数 8/6，复检后 11/6，未经确认仍只有一个来源，旧批次恢复被拒。人工恢复后两个通过，模拟 Luna 不符隔离，已关闭项无法恢复 |
| 状态库故障 | TestQualityStoreFailure 模拟文件被目录替代，落盘失败阻断，恢复旧库重新启动后未完成标记仍能阻断。TestQualityBreaker 损坏 JSON 时也阻断 |
| 本地 SDK | TestCoverage 拒绝缺 Luna、缺库、低分、空值、无校准和异常枚举。TestFinalOnly 验证 JSON/SSE 等价、乱序项、缺终态。TestHoldout 见下表 |
| 项目保护 | test-protected.py 临时 Git 仓库与独立 detached worktree，写原仓库得到 Operation not permitted。停止退出 75，原仓库 git status 为空，测试树只留下 +review，后续写入未执行 |
| 运行程序 | test-demo.py 验证 UI 接口、业务令牌不能执行管理操作、529 停止文件、复检、人工恢复和恢复后真实本地业务请求。另用 Chrome 临时浏览器配置点击并截图 |
| 导入 | 按用户导出结构重新生成不含真实字段值的两条合成记录。离线导入 2/2，面板两个来源、默认关闭，刷新字段未保留 |
| 编译和静态检查 | go build -trimpath 通过；go vet 覆盖 cmd/magpie-guard、internal/fingerprint、internal/gateway、internal/provider。系统链接器提示重复 objc，原仓库 proc 有 macOS API 弃用警告 |

## 固定测试集

每列为真实标签已知的三题组在本地严格分析后得到的候选概率。两组正例均精确命中预期并通过。两组 Luna 反例分别为 0.999999 和 0.999995，在每个策略下均隔离。重复使用相同反例，详见交付说明。

| 预期 | 第一组 | 第二组 |
|---|---:|---:|
| gpt-5.5 | 0.998978 | 0.999741 |
| gpt-5.6-sol | 0.996308 | 0.997623 |
| gpt-5.6-terra | 0.999944 | 0.997050 |
| gpt-6-luna | 0.999993 | 0.999989 |
| gpt-6.1-terra | 0.996706 | 0.999338 |
| gpt-6.2-astra | 0.996576 | 0.997761 |
| gpt-6.3-astra | 0.997598 | 0.972960 |

未做全仓回归、其他平台构建、真实供应商在线测试、真实 90 秒等待、系统通知中心截图、网站综合排名对照、真实客户端本地工具中断或已建立 WebSocket 的接管。真实 529 测试指假服务返回实际 HTTP 状态码。超时用 transport 注入截止时间，执行器测试用独立停止文件，网关生成停止文件另由可运行程序测试。其他客户端和进程不受该测试监听器约束。
