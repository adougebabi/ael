# AEL Server 部署（Docker Compose）

一个 AEL Server（内嵌看板）加一个 Caddy 反向代理，Caddy 负责 HTTPS。Server 数据放在命名卷 `server_data` 里，后端端口不对外暴露。

## 首次部署

1. 准备 `.env`：

   ```sh
   AEL_IMAGE=docker.io/<namespace>/ael-server:latest    # 跟随最新正式版；要固定就写 :0.3.1 或 @sha256 摘要
   CADDY_IMAGE=caddy:2.10.2                            # 固定版本
   AEL_SITE_HOST=ael.example.org                       # 公网域名；本机试用可填 localhost
   AEL_BIND_IP=0.0.0.0                                 # 默认只监听 127.0.0.1
   AEL_HTTPS_PORT=443
   ```

   和其他服务（例如 v2 Server）同机部署时，换一个 `COMPOSE_PROJECT_NAME`、`AEL_HTTPS_PORT`，以及不重叠的 `AEL_NETWORK_CIDR`、`AEL_SERVER_IP`、`AEL_PROXY_IP`。

2. 创建项目和第一个用户（运维容器不联网，只挂数据卷）：

   ```sh
   docker compose run --rm -T operator server project add demo --data /data
   docker compose run --rm -T operator server user add lin --data /data < password.txt
   ```

3. 启动：`docker compose up -d`。浏览器打开 `https://AEL_SITE_HOST` 登录。Agent token 在看板的「设置」里发放。

## 日常运维

| 做什么 | 命令 |
|---|---|
| 备份（运行中即可） | `docker compose run --rm operator server backup --data /data --out /backup/$(date +%F)` |
| 恢复 | 停服后把备份目录里的 `hub.db`、`tasks.db` 放回 `server_data` 卷 |
| 升级 Server | 用 `:latest` 时：`docker compose pull server && docker compose up -d`；固定版本时先改 `AEL_IMAGE`。客户端会在下次调用时提示 `ael upgrade` |
| 推荐客户端版本 | 默认等于 Server 版本；需要时在 `command` 里加 `--recommend-client X.Y.Z` |
| 健康检查 | 容器内置：`/ael server health` |

客户端升级（`ael upgrade`）从签名的 GitHub Release 下载并用 cosign 验证发布者，机器上需要安装 cosign。离线环境可用 `ael upgrade --from ael-client-VERSION-PLATFORM.tar.gz`。
