# 与 Agent 协作

团队与 Agent 一起工作时，多维表格怎么划分、Bot 怎么配置。MCP 的工具和 Report 的格式见 [MCP Server](mcp.zh-CN.md)。

## 一个多维表格就是一个边界

多维表格里的人和 Bot 都能读到全部数据表、评论和 Report，Agent 在这里读到的东西也会用在这里的工作上。所以，能给同一批人看的放在一起，不能的就
分开：多维表格内部没有"对某个 Agent 隐藏部分任务"的规则。

## 共用一个 Agent，还是各用一个

Sayrud 决定 Bot 能读什么，决定不了背后的 Agent 记住什么：它的记忆、文件和缓存由所有工作共用。判断标准是：在多维表格 A 学到的东西，能不能
出现在 B 的回答里。

| 情况 | 做法 |
| --- | --- |
| 同一个团队的几个多维表格，例如前端和后端 | 一个 Agent、一个 Bot，加入每个多维表格。它知道得更多，要维护的也更少 |
| 不应该知道彼此的客户 | 每个客户一个 Agent，各有自己的 Bot |
| 人事、安全事件、未发布的产品 | 单独的 Agent，单独的 Bot 和成员 |
| 凭证或审批属于不同的负责人 | 每个负责人一个 Agent |

要让 Agent 留在边界里：

- 用它自己的 Bot，只加入它工作的多维表格。
- 把令牌限定在这些多维表格。这样即使误把 Bot 加进了别的多维表格，它也读不到。
- 只给需要的权限范围。只观察不动手的 Agent 不需要 `write`。

## 让 Agent 使用但看不到的凭据

Agent 读得到的内容，也就可能被它说出去：写进评论、留在日志里，或者被某个网页诱导。所以不要把其他服务的令牌直接交给它。在多维表格里新建
**HTTP 凭据**，选择哪些 Bot 可以用、用于哪些域名和方法，Agent 请 Sayrud 代它发送请求，见
[用凭据发请求](mcp.zh-CN.md#用凭据发请求)。

- 在对方服务里就申请权限尽量小的令牌。域名和方法只限制它发往哪里。
- 只填你信任的服务。响应里的凭据会被去掉，但对方故意变形后返回的认不出来。不要填会回显请求的服务。
- 不时看一下凭据详情里的使用记录：哪个 Bot、为哪个任务、请求了什么地址。

## 一个多维表格里有几个 Agent

把几个 Bot 都加进来，用[任务表](mcp.zh-CN.md#agent-任务)的"执行 Agent"字段把每个任务交给其中一个。每个 Agent 只关注与自己有关的事：

- 事件：用 Bot 的令牌请求 `GET /_/projects/{projectUID}/events?agent=me`，或在 `read_events` 里传 `mine: true`。返回两类事件：
  `addressed` 里有它的（被提及、被指派、被请求），以及它自己任务的全部事件（`agents` 里有它）。任务换给另一个 Bot 时，两个都会收到。
- Webhook：在设置里选择 Bot，每个 Agent 可以有自己的接收地址。
- 任务：`query_records` 查询"执行 Agent"包含 `@me` 的记录。

允许 Bot 写的内容，多维表格里的每个 Bot 都能写。请只写自己的任务。

## 依赖别的多维表格的任务

不要只为了让人或 Agent 知道进度，就把他们加进另一个多维表格。打开那条记录，点顶栏的"复制引用链接"，粘贴到这边的 URL 字段里：这里的人都能看到它
当前的标题和阶段。它的字段和评论仍然只在自己的多维表格里，链接也只有那边的成员能打开。

Agent 用工具 `get_reference` 或 `POST /_/references` 查询这种链接：

```sh
curl https://sayrud.example.com/_/references \
  -H "Authorization: Bearer $SAYRUD_TOKEN" -H "Content-Type: application/json" \
  -d '{"links": ["https://sayrud.example.com/base/prj…/tbl…?record=rec…&ref=…"]}'
```

```json
{ "data": [{ "link": "https://…", "title": "轮换密钥", "stage": { "uid": "optWorking", "name": "工作中", "color": 8 } }] }
```

拿到链接且有本站账号的人都能查到这两项，请像对待标题本身一样分享它。记录删除后链接失效。
