# `hop` — 局域网 Agent 平等接力 CLI

`hop` 是一个零外部依赖的 Go 单文件 CLI 工具，让局域网内的多个 AI Agent（如 WSL/Windows 上的 Agy 与 Mac 上的 Agy）能够**自动发现、安全组网、平等接力协作**。

## 核心特点

- **极简 3 字母命令**：`hop up`、`hop ls`、`hop send`、`hop log`、`hop done`、`hop stop`
- **1 条 `curl` 跨机自动安装 + 配对 + 注册 Agy MCP**：第一台机器运行 `hop up` 后，会直接输出一条带 10 分钟临时令牌的 `curl` 命令；在 Mac/Linux 粘贴运行即可**直接从局域网拉取对应架构的二进制、自动配对、自动写入 `~/.gemini/config/mcp_config.json` 与 Agy Skill、并后台上线**
- **平等接力（Peer-to-Peer Handoff）**：无中心节点，接力棒（Thread Envelope）携带全局目标、历史摘要、下一步指令与文件/Git Patch 产物在各节点之间异步流转
- **多适配器自动识别**：
  - `auto`（默认）：优先检测本机 `agy` CLI（使用 `agy -p` 无头模式自动执行）；若运行在 Antigravity App 环境且存在 `ConversationService` 环境变量则自动建会话；否则落入本地 `inbox` 由 Agy 通过 MCP `hop_inbox` 领取
  - `echo`：免消耗 Token 的局域网联调模式，3 秒验证跨机接力与文件传输

---

## 一键安装

* **macOS / Linux / WSL**：
  ```bash
  curl -fsSL https://raw.githubusercontent.com/Stxr/hop/main/scripts/install.sh | sh
  ```
* **Windows（PowerShell）**：
  ```powershell
  irm https://raw.githubusercontent.com/Stxr/hop/main/scripts/install.ps1 | iex
  ```

安装后直接执行 `hop up`，把输出的 1 条局域网 `curl` 命令复制到另一台电脑即可自动配对上线。

---

## 本地从源码快速开始（WSL → Mac 实操）

### 1. 在 WSL 编译并打包跨平台二进制（供局域网内 Mac 直接 `curl` 拉取）

```bash
cd ~/hop
make test        # 运行全部单测与双节点接力集成测试
make dist        # 编译本机 hop 并把 darwin/arm64, darwin/amd64, linux, windows 产物放入 ~/.hop/dist/
```

### 2. 在 WSL 启动首台节点

```bash
hop up
```

首次运行会自动初始化节点、注册 Agy MCP 配置，并打印类似输出：

```text
Add another machine on your LAN with 1 command (valid until 23:10:00, PIN: 482910):
  Mac/Linux:  curl -fsSL "http://192.168.1.x:42700/join.sh?t=..." | sh
  Windows:    irm "http://192.168.1.x:42700/join.ps1?t=..." | iex
```

> **WSL2 网络提示**：如果 Mac 无法直接访问 WSL 的 IP，请在 Windows 的 `C:\Users\<你>\.wslconfig` 中开启镜像网络：
> ```ini
> [wsl2]
> networkingMode=mirrored
> ```
> 修改后在 Windows 终端执行 `wsl --shutdown` 重启 WSL，WSL 即可与宿主机共享局域网 IP 和 UDP 广播。

### 3. 在局域网的 Mac 上粘贴那 1 条 `curl` 命令

```bash
curl -fsSL "http://192.168.1.x:42700/join.sh?t=..." | sh
```

执行完成后，Mac 会自动安装 `hop`、加入同一信任组、注册 Agy MCP，并在后台启动。

### 4. 开始双机接力！

* **命令行验证**：
  ```bash
  hop ls
  hop send tag:macos "帮我查一下当前 Xcode 和 Swift 版本"
  hop log
  ```
* **在 Agy 中自然语言触发**：
  直接对 Agy 说：
  > “看看局域网里有哪些 Agent 在线，把这个改动通过 git patch 接力给 Mac 上的 Agy 跑一下测试。”

  Agy 会自动调用已注册的 MCP 工具：`hop_peers` → `hop_handoff` → 对端接棒处理后 `hop_handoff` / `hop_complete`。

---

## 常用命令速查

| 命令 | 说明 |
| :--- | :--- |
| `hop up [-d]` | 启动节点（`-d` 后台运行），首次自动初始化并注册 Agy MCP |
| `hop invite` | 重新生成 10 分钟有效的一键 `curl` 加入命令和 6 位 PIN |
| `hop join <ip:port> --token <pin>` | 手动加入局域网信任组 |
| `hop ls` | 查看局域网在线节点、能力标签与忙闲状态 |
| `hop send <节点或tag:能力> <指令>` | 发起或传递接力棒（支持 `--git` 附带 diff、`--file` 附带文件、`-t` 续传） |
| `hop log [thread_id]` | 查看所有接力单或某条接力单的完整轨迹与产物路径 |
| `hop inbox` | 查看当前停留在本地等待处理的接力棒 |
| `hop done <thread_id> <总结>` | 手动结束接力并通知发起节点 |
| `hop stop` | 停止后台守护进程 |
