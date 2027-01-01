<h1 align="center">
  <img src="web/logo.svg" alt="Floway" width="120" height="120"><br>
  Floway-Go
</h1>

Floway-Go是面向编程助手和API客户端的自托管LLM网关。它提供Web管理面板，通过兼容OpenAI、Anthropic和Gemini的API接入ChatGPT、GitHub Copilot、Claude Code、Kimi Code、Azure、Vertex AI、Ollama及自定义HTTP服务。

服务端采用Go独立重写，移植基准为[Menci/Floway](https://github.com/Menci/Floway)的[`d4213c62`](https://github.com/Menci/Floway/commit/d4213c62acebdc783852b89d41d097f01964391a)。Dashboard和Plugin SDK[锁定到同一版本](web/release.json)。

## 性能

2027-01-01在同一台Apple M1 Pro上测试流式Chat。64并发下，Floway-Go（`626c1fc`）的吞吐量为原版Node.js（`d4213c62`）的**3.25倍**。在另一次持续60秒的测试中，Go版的进程RSS中位数低了**89.8%**。

| 指标 | 原版Node.js | Floway-Go（4P） |
|---|---:|---:|
| 64并发吞吐量 | 1,422请求/秒 | **4,616请求/秒** |
| 256并发吞吐量 | 1,377请求/秒 | **4,454请求/秒** |
| 256并发P99延迟 | 347.87ms | **166.53ms** |
| 64并发持续60秒，RSS中位数 | 683.3MiB | **69.4MiB** |

两端使用内存SQLite和模拟上游，计时覆盖完整SSE响应，不含网络和模型推理。4P表示`GOMAXPROCS=4`。RSS包含各自的测试框架。[测试方法和历次结果](docs/benchmarks.md)

## 启动

升级前请备份数据目录。服务启动时自动执行数据库迁移，回退镜像不会降级数据库。

本版使用Plugin SDK epoch 2。旧版插件上传后会标记为不兼容。请按[新版插件规范](docs/spec/gateway-plugins-shared.md)调整manifest和自定义上游的kind，用配套SDK重新构建，并在管理面板确认插件已激活。

设置管理员密码，再选择一种启动方式。请替换示例密码。

```sh
export ADMIN_KEY='replace-with-a-secret'
```

**Docker**（Linux amd64和arm64）

```sh
docker run -d --name floway --restart unless-stopped \
  -p 127.0.0.1:8788:8788 -e ADMIN_KEY -v floway-data:/data \
  ghcr.io/xiaomengxinx/floway-go:latest
```

此命令只向本机开放端口，数据保存在`floway-data`卷中。[使用Compose、固定版本和更新镜像](docs/configuration.md#docker-compose)

**从源码构建单文件**（Go 1.27.4和Make，在项目根目录执行）

```sh
make embed
NODE_ENV=production ./floway
```

首次构建从GHCR下载并校验Web和SDK，随后复用本地缓存。默认只监听本机，数据保存在`./data`。如需独立部署静态资源，见[磁盘构建](docs/configuration.md#web-assets)。

## 使用

打开<http://127.0.0.1:8788>，邮箱或用户名留空，用`ADMIN_KEY`登录。

1. 在 **Providers → Upstreams** 添加上游。
2. 在 **Services → API keys** 创建客户端密钥。
3. 将OpenAI兼容客户端的Base URL设为`http://127.0.0.1:8788/v1`，填入刚创建的密钥。编程助手也可以通过 **Agent Setup** 配置。

[运行配置](docs/configuration.md) | [架构](docs/architecture.md) | [兼容性](docs/known-quirks.md) | [MIT](LICENSE) | [第三方声明](NOTICE)
