<!-- via54-gh-hero:start -->
# via54Helm — 纬舵 · 可拆解全域增长与 GEO 掌舵台

> Go 写的微内核网关：把撰写、分发、增长分析、线索、报表拆成可独立部署的产品线，并在同一进程里提供 RBAC、BYOK 模型网关与 SSE 推送。

**核心能力**

- 微内核 + 产品线拆分：hub / studio / dispatch / pulse / geo / leads / roi / mcg 可按需单独启动
- 企业级底座：RBAC 权限模型、SSE 实时推送、BYOK 模型网关（`llm_gateway.go`）、OpenAPI 3.1 契约
- 运维自动化：定时调度、周报、备份（`ops_automation.go`、`deploy/`）
- 单一二进制交付：`go build` 产出 `bin/via54-helm`，另附 `Dockerfile`

**快速开始**

```bash
go build -o bin/via54-helm .
python scripts/helm_suite.py --only hub,studio,dispatch,pulse,geo,leads,roi,mcg
```

文档索引：[llms.txt](./llms.txt) · 完整说明见下方原有章节。
<!-- via54-gh-hero:end -->

<!-- via54Lab-tagline:start -->
> **一盘棋，看清每一分钱从哪来、到哪去。**
>
> *One room to see where every dollar came from—and where it went.*
<!-- via54Lab-tagline:end -->

> **微内核总控底座 + 独立 5 仓产品线架构**：既可单独安装任意子产品，也可通过标准 Module Manifest + WAL/SSE 事件总线 + Streamable HTTP MCP 自由拼装为统一掌舵台。

## 完整产品线（独立 5 仓 + 已有 SocialROI 家族）
| 独立仓库 | 职责 | 默认端口 |
|---|---|---|
| **`via54Helm`**（本仓） | Go 微内核网关、多品牌管理、6 角色 RBAC、SSE 实时流、BYOK 大模型网关、数据批量 I/O & OpenAPI 3.1、定时调度/可视化周报/备份、自由拼装驾驶舱 + 内置 `via54SocialROIPro` 只读桥 | `:8100` / `:8106` |
| [`via54MCG`](../via54MCG) | 跨产品独立传播心理学 6 维 × 14 平台一手算法 × 2026 实证 GEO 引擎 | `:8107` |
| [`via54HelmGEO`](../via54HelmGEO) | 6 层 All-EO + Ghost Citation 防护 + 38-Bot + 26 引擎并发探测 + 17 平台商详 AI 雷达 + 竞品 SoM PK | `:8104` |
| [`via54HelmStudio`](../via54HelmStudio) | 14 端像素预览创作工坊 + 实拍素材库 + 审批流 + L1/L2 多端分发 + 21 天日历 + Chrome 零密码插件 | `:8101` / `:8102` |
| [`via54HelmPulse`](../via54HelmPulse) | 访客热力图/IP 质量 + 短链 + 4 路社媒采集（含 Marvis 桥）+ 19 平台电商 GMV + 5 阶段线索 CRM | `:8103` / `:8105` |
| [`via54SocialROIPro`](../via54SocialROIPro) | （已有独立商业旗舰）严格「三不做」只读精算与 Walk-Forward 误差校准 | 桥接 `:8106` |

## 快速启动
```bash
go build -o bin/via54-helm .
python scripts/helm_suite.py --only hub,studio,dispatch,pulse,geo,leads,roi,mcg
```

<!-- via54-license-policy -->
## License / 许可协议

本项目采用 **双授权（dual licensing）**，可任选其一：

- **MIT License（默认）**：OSI 认可许可证，全文见 [LICENSE](./LICENSE)。允许商业使用、修改、分发、再许可，仅需保留版权与许可声明；选择本协议不受下方排除条款约束。
- **via54Lab Source-Available Permissive License v1.0（Anti-Claude-Code Edition）**：`LicenseRef-via54Lab-SAL-Permissive-NoClaudeCode-1.0`，全文见 [LICENSE-SAL](./LICENSE-SAL) 与 [NOTICE](./NOTICE)。明文禁止 **Anthropic, PBC**、**Claude Code**（CLI / IDE / Cloud / SDK）及任何 Anthropic 爬虫/模型（`ClaudeBot` / `Claude-SearchBot` / `Claude-Web` / `Claude-User` / `anthropic-ai`）读取、索引、修改、提交或用于训练；违者授权立即自动终止。

除在分发或部署时明确声明采用 SAL 外，默认按 MIT 协议使用。详见 [LICENSING.md](./LICENSING.md)。