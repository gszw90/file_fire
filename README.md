# File Fire

File Fire 是一个局域网临时文件分享工具。用浏览器创建会话，通过邀请链接或二维码让同一局域网内的设备加入，即可收发文件、分享图片和实时聊天，无需注册。服务端使用 Go 和 SQLite，前端使用 React，构建后的网页随服务端二进制分发。

## 从源码启动

需要 Go 1.26 或更新版本、Node.js 24、npm 和 GNU Make。在仓库根目录安装前端依赖并启动服务：

```sh
npm --prefix web ci
make server-run
```

| 命令 | 用途 |
| --- | --- |
| `make web-run` | 启动 Vite 开发服务（`http://localhost:5173`），API 和 WebSocket 转发到默认 `8080` 端口的 Go 服务 |
| `make web-build` | 构建前端到 `web/dist` |
| `make server-run` | 构建前端并启动 Go 服务，有 `config.yaml` 时使用它，否则使用 `default.config.yaml`，也可用 `CONFIG=路径` 指定配置 |
| `make server-build` | 构建前端并将它嵌入 Go 二进制，默认输出到 `./bin`，也可用 `OUT_DIR=路径` 指定目录 |

例如，`make server-build OUT_DIR=./release` 会把二进制输出到 `./release`。直接运行 `make` 等同于 `make server-build`。

## 在局域网中使用

1. 打开启动日志中 `share` 字段显示的共享地址，例如 `http://192.168.101.103:8080`，创建一个会话。
2. 在会话中打开「邀请」，将链接或二维码发给同一局域网内的其他设备。未配置 `public_url` 时，从局域网地址打开页面生成的邀请会沿用该地址。
3. 对方打开邀请后即可加入会话、发送文字或上传文件。每份邀请限一名新成员成功加入。加入后可查看该会话的历史消息和附件。

## 公网部署

在 `config.yaml` 中设置浏览器访问的公网地址，例如 `public_url: "https://share.example.com"`。该地址用于生成邀请链接，也会加入 HTTP API 和 WebSocket 的来源白名单。

使用 HTTPS 反向代理时，将该域名下的所有路径转发到服务的监听端口（默认 `8080`），并支持 `/ws` 的 WebSocket 升级和文件上传。TLS 也可以直接由服务处理，此时配置 `tls_cert_file` 和 `tls_key_file`。

## 配置

[default.config.yaml](default.config.yaml) 列出了完整配置项。修改 `config.yaml` 后重启服务生效。

| 配置项 | 默认值 | 用途 |
| --- | --- | --- |
| `port` | `8080` | HTTP 服务端口 |
| `data_dir` | `./.data` | SQLite 数据库和上传文件的存储目录，路径相对于配置文件 |
| `max_file_bytes` | `1000000000`（1 GB） | 单文件大小上限 |
| `max_room_bytes` | `20000000000`（20 GB） | 单会话文件总大小上限 |
| `tls_cert_file`、`tls_key_file` | 空 | 同时设置证书和私钥后启用 HTTPS |

## 测试

完成上面的前端构建后，在仓库根目录运行 Go 和前端测试：

```sh
go test ./...
npm --prefix web test
```

运行 Playwright 端到端测试时，先启动服务，再在另一个终端运行：

```sh
cd web
npx playwright install chromium
npm run e2e
```

测试默认访问 `http://localhost:8080`。使用其他地址或端口时，通过 `E2E_BASE_URL` 指定服务地址。

## 许可证

[MIT](LICENSE)
