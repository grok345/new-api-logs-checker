# new-api-logs-checker

[English](README.en.md) | 中文

面向 [new-api](https://github.com/QuantumNous/new-api) 中转站的**只读**渠道巡检控制台。

它在后台按主键增量读取 new-api 的 `logs` 表，提前把指标聚合到本地 SQLite。页面查看、邮件报表、Telegram 告警都只读本地数据，**几乎不给生产数据库增加负担**，打开多少次都一样。

![巡检](docs/images/dashboard.png)

## 项目亮点

- **不拖累生产库**：用只读账号按主键增量读取日志，先聚合到本地 SQLite。页面、报表和告警都只查本地，打开多少次都一样。
- **一张表看清所有渠道**：按「分组 → 供应商 → 渠道 → 模型」或「分组 → 模型 → 渠道」展开，成功率、报错、耗时、流速和费用都在一起，异常标红。
- **分清「用户成功率」和「渠道成功率」**：前者按重试后的最终结果算，反映用户的实际体验；后者按每次尝试算，反映渠道本身的质量。
- **发现掉包和降级模型**：对比上游实际返回的模型名，并按流速基准标出偏快或偏慢的渠道。
- **出问题主动通知**：报错突增、0 token、首字慢、流中断、渠道被自动禁用时发 Telegram 告警，恢复后也会通知。
- **供应商余额集中查看**：支持 new-api / one-api、sub2api、OpenRouter、DeepSeek、硅基流动和 Moonshot，余额低于提醒值时告警。

## 更多功能

**指标与分析**

- 时间段：15 分钟 / 1 小时 / 4 小时 / 12 小时 / 24 小时 / 今天 / 昨天 / 最近 7 天，可以和上一周期对比。
- 报错：报错率、Top5 状态码和对应的报错文本；流异常中断率。
- 耗时：首字耗时、总耗时（流式和非流式分开）的 P50 / P90 / P99、慢请求占比和分布图。
- 输出：0 / 小 / 大 token 的次数和比率（阈值可设置）；流速算法和 new-api 日志页一致。
- 费用：总费用、单次平均费用（不计费用为 0 的请求）。
- 用户错误（默认 400 / 413，可设置）和用户主动断开单独列出，不计入用户成功率。

**报表与推送**

- 定时邮件报表：可以建多份，分别设置发送时间、时间段、分组、收件人和内容粒度。
- 定时推送到 Telegram：发送按模型汇总的图片或文本，不含渠道名和费用。

**使用体验**

- 供应商按渠道名关键字或渠道 tag 归类，改了规则，历史数据立即按新规则显示。
- 列宽、列顺序和显示的列都可以调整；可以一键隐藏渠道名和费用，方便截图分享。
- 手机上自动切换为精简视图，优先显示模型和成功率。

**安全与资源占用**

- 访问路径随机生成，其他路径一律返回 404；密码登录，有防暴力破解。
- 数据库账号只授权需要的列，读不到渠道 key 和用户信息。
- SMTP 密码、Telegram Token、供应商 API Key 和访问令牌加密保存，页面默认只显示掩码。
- 每 10 秒读一次新增日志，历史回填自动限速，较早的数据只在低峰时段回填；容器限制 0.5 核 / 256MB。

各项指标的详细口径见 [docs/DESIGN.md](docs/DESIGN.md#9-指标定义)。

## 截图

| 报错详情 | 流速分布与基准 |
|---|---|
| ![](docs/images/detail-errors.png) | ![](docs/images/detail-flow.png) |

| 供应商规则 | 邮件报表 |
|---|---|
| ![](docs/images/settings-vendors.png) | ![](docs/images/report-email.png) |

**采集状态**：数据延迟、历史回填进度、日志解析是否正常、本地数据库大小。

![采集状态](docs/images/status.png)

## 快速开始

```bash
git clone https://github.com/grok345/new-api-logs-checker.git && cd new-api-logs-checker
cp .env.example .env        # 填写 NEWAPI_NETWORK、SOURCE_DSN（只读账号）、SECRET_KEY、TZ
mkdir -p data config
docker compose pull && docker compose up -d   # 镜像：ghcr.io/grok345/new-api-logs-checker
docker compose logs checker | head -20         # 访问路径和初始密码
```

完整步骤见 **[docs/DEPLOY.md](docs/DEPLOY.md)**，包括：创建只读账号、配置 Nginx、上线后如何和 MySQL 的直接查询结果核对。

**备份**：设置、访问路径和密码都保存在 `./config` 目录（`settings.json`、`auth.json`），备份它和 `.env` 即可；`./data` 里是采集的实时数据，不用备份。

checker 是**独立的 compose 项目**，只加入 new-api 所在的 docker 网络。在它的目录里执行 `up` / `down` / `build`，都不会影响 new-api、MySQL 和 Redis。

## 本地开发

不需要 MySQL，用内置的模拟数据源：

```bash
cd web && npm ci && npm run build && cd ..
make dev-mock        # http://127.0.0.1:18090/c-dev/   密码 devpassword
```

或者用真实的 MySQL 8.2（需要 Docker）：

```bash
make dev-db          # 启动开发用的空 MySQL
make mockgen         # 建 new-api 表和只读账号，写入历史并持续写入模拟流量
make dev
```

前端热更新：先运行 `make dev-mock`，再在 `web/` 目录执行 `npm run dev`，Vite 会把 `/api` 请求代理到 checker。

```bash
make test            # 单元测试
go test -run x -bench ProductionScale ./internal/store   # 大数据量下的查询基准测试
```

## 工作原理

```
new-api ──写──▶ MySQL ──(只读账号, WHERE id > 游标 LIMIT 2000)──▶ checker ──▶ SQLite（1 分钟 / 10 分钟 / 1 小时预聚合）
                                                                    ├─▶ Web 控制台
                                                                    ├─▶ 定时邮件报表
                                                                    └─▶ Telegram 告警
```

- 指标都是可以相加的计数和固定分桶的直方图，任意时间段的结果 = 时间段内各个时间桶相加。
- 自增 ID 并发提交时可能乱序：检测到的 ID 空洞会在 2 分钟内回查补齐。
- 游标、空洞列表和聚合增量写在同一个事务里，进程重启后不会重复计数，也不会漏数。

设计细节见 [docs/DESIGN.md](docs/DESIGN.md)。

## 兼容性

已在 new-api v1.0.0-rc.49 / rc.51 上核实过表结构和 `logs.other` 的字段。更早的版本可能缺少 `frt`、`stream_status`、`response_model` 等字段，对应的指标会显示为空，其他功能不受影响。报错类指标需要 new-api 开启 `ERROR_LOG_ENABLED=true`。

## License

[MIT](LICENSE)

Developer community · [LINUX DO](https://linux.do)
