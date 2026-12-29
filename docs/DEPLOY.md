# 部署与运维指南

本文假设 new-api 用 docker compose 部署，MySQL 容器名为 `mysql`，宿主机上已经有 Nginx 和 HTTPS 站点。请把文中 `<…>` 替换成你自己的值。

> 原则：checker **只读** new-api 的数据库，并且是独立的 compose 项目。下面每一步都不会重启或修改 new-api / MySQL / Redis。

---

## 1. 创建只读账号（列级授权）

```bash
docker exec -it mysql mysql -uroot -p
```

```sql
CREATE USER 'checker_ro'@'%' IDENTIFIED BY '<强随机密码>' WITH MAX_USER_CONNECTIONS 3;

GRANT SELECT (id, type, created_at, `group`, channel_id, model_name,
              prompt_tokens, completion_tokens, quota, use_time, is_stream,
              content, other)
  ON `new-api`.logs TO 'checker_ro'@'%';

-- other_info 只用来显示渠道被自动禁用的原因，可以不授权
GRANT SELECT (id, name, type, status, `group`, models, tag, priority, weight, other_info)
  ON `new-api`.channels TO 'checker_ro'@'%';

FLUSH PRIVILEGES;
```

- 这个账号读不到 `channels.key`、`base_url`，也读不到日志里的用户名、令牌名和 IP。
- checker 每次建立连接都会设置 `max_execution_time=5000`，任何 SELECT 超过 5 秒都会被 MySQL 自动终止。
- 生成强密码：`openssl rand -base64 24 | tr -d '/+='`

## 2. 查出 new-api 所在的 docker 网络

```bash
docker inspect mysql -f '{{range $k,$v := .NetworkSettings.Networks}}{{$k}} {{end}}'
# 例如输出：new-api_default
```

## 3. 获取部署文件并配置

```bash
git clone https://github.com/grok345/new-api-logs-checker.git /opt/new-api-logs-checker
cd /opt/new-api-logs-checker
cp .env.example .env
mkdir -p data config
```

部署只需要 `docker-compose.yml`、`.env` 和两个目录：

| 宿主机目录 | 容器内 | 内容 |
|---|---|---|
| `./config` | `/config`（可写） | 配置文件：`settings.json`（设置页的全部内容，密钥加密保存）、`auth.json`（访问路径和密码哈希）、`secret.key`（只在 `.env` 没有设置 `SECRET_KEY` 时生成）；也可以放首次启动的种子文件。**备份这个目录和 `.env` 即可** |
| `./data` | `/data` | 本地 SQLite 数据库（采集的实时数据，可以随时重建，**不用备份**） |

镜像默认拉取 GitHub Actions 从 main 分支自动构建的 `ghcr.io/grok345/new-api-logs-checker:latest`。想固定版本，在 `.env` 里设置 `CHECKER_IMAGE=ghcr.io/grok345/new-api-logs-checker:1.4.0`（可用版本见 GitHub 的 Releases / Packages 页面）。想自己构建，把 `docker-compose.yml` 里的 `# build: .` 取消注释，然后用 `docker compose up -d --build`。

> **镜像访问权限**：GHCR 新发布的镜像包默认是**私有**的。二选一：
> - 在 GitHub → 头像 → Your profile → Packages → `new-api-logs-checker` → Package settings → Change visibility，改成 Public；
> - 或者在服务器上登录：`echo <有 read:packages 权限的 PAT> | docker login ghcr.io -u grok345 --password-stdin`。

编辑 `.env`：

| 变量 | 说明 |
|---|---|
| `NEWAPI_NETWORK` | 第 2 步查到的网络名 |
| `SOURCE_DSN` | `checker_ro:<密码>@tcp(mysql:3306)/new-api?timeout=5s&readTimeout=30s` |
| `TZ` | 和 new-api 一致，例如 `Asia/Shanghai`。「今天 / 昨天」的边界和报表的发送时间都按这个时区计算 |
| `SECRET_KEY` | `openssl rand -hex 32` 生成。用来加密 `config/settings.json` 里的 SMTP 密码、Telegram Token 和供应商 Key。**改了以后，已保存的密钥都要重新填写**；恢复备份时要用同一个值 |
| `BASE_PATH` | 可选。不填的话，首次启动时随机生成 |
| `ADMIN_PASSWORD` | 可选。不填的话，首次启动时随机生成并打印一次 |
| `VENDOR_RULES_SEED` / `SETTINGS_SEED` | 可选。首次启动时导入的种子文件（见第 4 步） |

## 4.（可选）准备种子文件

把供应商规则和初始设置放进 `./config/`（这个目录不提交到 git，挂载为 `/config`）：

```bash
cp config/vendor-rules.example.json config/vendor-rules.json   # 改成你自己的规则
cp config/settings.example.json     config/settings.json        # 分组、报表计划等
```

然后在 `.env` 里打开这两行：

```ini
VENDOR_RULES_SEED=/config/vendor-rules.json
SETTINGS_SEED=/config/settings.json
```

种子文件**只在首次启动（还没有 `config/settings.json`）时导入**，之后一律以设置页为准：设置页保存的内容写在 `config/settings.json`。如果种子文件本身就放在 `config/settings.json`，导入后原文件改名为 `settings.json.bak` 保留。

## 5. 启动

```bash
docker compose pull
docker compose up -d
docker compose logs checker | head -20
```

容器以 root 启动，入口脚本会先把 `./data` 的属主改成镜像里的非 root 用户 `checker`（uid 65532），然后降权运行程序，所以不需要手动 `chown`。

日志里会打印访问路径；首次启动、并且没有设置 `ADMIN_PASSWORD` 时，还会打印初始密码（**只显示这一次**）：

```
================================================================
 new-api-logs-checker 控制台
 访问路径 : /c-xxxxxxxxxxxx/   （监听 :8090）
 初始密码 : xxxxxxxxxxxxxxxx
================================================================
```

启动后，checker 会先从当前的 `MAX(id)` 开始实时采集，同时往回回填：

- **第一阶段**：最近 48 小时，随时运行，带自适应节流。
- **第二阶段**：继续补到 14 天，只在低峰时段（默认 02:00–07:00）运行。

进度可以在「采集状态」页查看。

## 6. 配置 Nginx

在 new-api 现有站点的 `server { }` 块里、`location /` **之前**加入以下配置（模板见 `deploy/nginx.example.conf`）：

```nginx
location ^~ /c-xxxxxxxxxxxx/ {
    proxy_pass http://127.0.0.1:8090;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    access_log off;
}
```

```bash
nginx -t && nginx -s reload
```

然后用浏览器打开 `https://<你的域名>/c-xxxxxxxxxxxx/`。其他任何路径都会返回 404。

## 7. 登录后的初始设置

1. **设置 → 供应商规则**：确认归类结果，处理「未归类」的渠道。
2. **设置 → 邮件报表**：
   - 选择邮箱预设（163 对应 `smtp.163.com:465` SSL），填写账号和**客户端授权码**（在 163 网页版「设置 → POP3/SMTP/IMAP」中开启 SMTP 后获取），保存后发送测试邮件。
   - 设置报表的发送时间、统计时间段、分组和收件人，可以先「预览」看效果。
3. **设置 → Telegram 告警**：
   - 找 @BotFather 创建机器人，得到 Bot Token。
   - 给机器人发一条消息，再打开 `https://api.telegram.org/bot<token>/getUpdates`，从返回结果里找到你的 chat id。
   - 填好后保存，点「发送测试消息」确认能收到。
4. **设置 → 登录密码**：修改初始密码。

## 8. 上线验收：和 MySQL 直接查询的结果核对

选一个已经结束的 15 分钟窗口（例如今天 10:00–10:15）。

**① 在 MySQL 里直接查**（只扫这 15 分钟的数据，走 `created_at` 索引，负担很小）：

```sql
SELECT channel_id, model_name,
       SUM(type = 2)                              AS ok,
       SUM(type = 5)                              AS err,
       SUM(type = 2 AND completion_tokens = 0)    AS zero_tok,
       ROUND((SUM(IF(type = 2, quota, 0)) - SUM(IF(type = 6, quota, 0))) / 500000, 4) AS cost_usd
FROM logs
WHERE created_at >= UNIX_TIMESTAMP('2026-01-01 10:00:00')
  AND created_at <  UNIX_TIMESTAMP('2026-01-01 10:15:00')
  AND `group` = '<分组>' AND type IN (2, 5, 6)
GROUP BY channel_id, model_name
ORDER BY channel_id, model_name;
```

**② 查控制台的数据**：先登录控制台，然后在同一个浏览器里打开下面的地址（`from`/`to` 是同一窗口的 unix 秒，可以用 `date -d '2026-01-01 10:00:00' +%s` 计算）：

```
https://<域名>/c-xxxx/api/tree?groups=<分组>&from=<from>&to=<to>
```

逐个比对每个渠道 / 模型的 `m.ok`、`m.err`、`m.zero`、`m.cost`，应该完全一致（费用已扣除退款，即 type=6 的日志）。被设置为「不统计 token」的模型（例如 embedding、生图），`m.zero` 显示为 0。注意：如果 `model_name` 经过了模型映射，控制台会按「请求模型 + 上游模型」拆开显示，比对时把同一个请求模型的几行加起来即可。

**③ 观察 24 小时的资源占用**：

```bash
docker stats --no-stream new-api-logs-checker mysql
```

## 9. 日常运维

| 操作 | 命令 |
|---|---|
| 查看日志 | `docker compose logs -f --tail=100 checker` |
| 升级 | `docker compose pull && docker compose up -d`（设置在 `./config`、数据在 `./data`，不受影响）。compose 文件有更新时先 `git pull` |
| 查看当前版本 | 页面右上角，或 `docker compose exec checker checker version` |
| 进入容器 | `docker compose exec checker bash`（root 身份；镜像里有 bash、curl、sqlite3） |
| 重启 | `docker compose restart checker` |
| 停止 | `docker compose down`（不会删除数据卷） |
| 备份 | `tar czf checker-config-$(date +%F).tgz config .env`（只需要配置目录和 `.env`；`./data` 是实时数据，不用备份） |
| 恢复 | 把备份解压到部署目录（`config/` 和 `.env`），`docker compose up -d`。设置、访问路径、密码都和原来一样；本地数据库为空时按回填设置重新采集 |
| 忘记访问路径 | `docker compose logs checker \| grep 访问路径`，或者在 `.env` 里设置 `BASE_PATH` 后重启 |
| 忘记密码 | 在 `.env` 里设置 `ADMIN_PASSWORD` 后执行 `docker compose up -d`（环境变量里的密码优先生效） |
| 从头重新采集 | `docker compose down && rm -rf data/* && docker compose up -d`（只删除本地数据，设置保留） |
| 完全重置 | `docker compose down && rm -rf data/* config/settings.json config/auth.json`（**设置、访问路径和密码也一起删除**） |
| 卸载 | `docker compose down && rm -rf /opt/new-api-logs-checker`，然后在 MySQL 里执行 `DROP USER 'checker_ro'@'%';` |

### 常见问题

- **采集状态里报 `Error 1143 … command denied … column`**：只读账号缺少某一列的权限，按第 1 步重新执行 GRANT。
- **`dial tcp: lookup mysql … no such host`**：`NEWAPI_NETWORK` 填错了，checker 没有加入 MySQL 所在的网络。
- **`pull access denied` / `denied`**：GHCR 镜像包还是私有的，见第 3 步的「镜像访问权限」。
- **`unable to open database file` / `permission denied`**：`./data` 不可写。正常情况下入口脚本会自动修正属主；如果在 compose 里用 `user:` 指定了非 root 用户运行，需要自己 `chown -R 65532:65532 data config`。
- **`配置目录 /config 不可写`**：v1.4 起设置保存在 `./config`，它不能再以只读方式挂载。把 `docker-compose.yml` 里的 `./config:/config:ro` 改成 `./config:/config`（或 `git pull` 拿到新的 compose 文件），然后 `docker compose up -d`。
- **数据延迟一直很大**：在「采集状态」页查看最近错误；如果是正在追赶进度（启动后或停机一段时间后），会显示「追赶中」，追完后会自动恢复。
- **「今天」的数据和预期差了几个小时**：检查 `.env` 里的 `TZ` 是否和 new-api 一致。
- **升级 new-api 后解析健康告警**：说明 `logs.other` 的字段格式变了，请提 issue，并附上一条脱敏后的 `other` 样本。

## 10. 进入容器排查问题

```bash
docker compose exec checker bash
```

镜像基于 Alpine，带有 bash、curl、sqlite3。常用命令：

```bash
checker version                                   # 当前版本
curl -s localhost:8090/healthz                    # 服务是否存活
nc -zv mysql 3306                                 # 能否连到 new-api 的 MySQL（网络是否加对）
sqlite3 /data/checker.db '.tables'                # 查看本地库的表
sqlite3 /data/checker.db "SELECT k, substr(v,1,80) FROM state WHERE k <> 'session_key'"   # 游标、回填状态
du -sh /data                                      # 本地数据占用
```

本地库是 WAL 模式，checker 运行时用 sqlite3 只读查询是安全的；**不要在 checker 运行时修改本地库**。

## 11. 资源占用参考（约 1000 RPM）

| 项 | 实际情况 |
|---|---|
| MySQL | 每 10 秒 1 次主键范围查询 + 每分钟 1 次 channels 小表查询；回填期间每批 2000 行，批间至少间隔 0.5 秒 |
| checker | 内存几十 MB（容器上限 256MB），CPU 平时 < 2%（上限 0.5 核） |
| 本地数据库 | 约 360 个活跃序列时约 250MB（3 天分钟级 + 90 天小时级） |
