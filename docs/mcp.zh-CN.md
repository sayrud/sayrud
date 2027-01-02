# MCP Server

[English](mcp.md)

Sayrud 内置 [MCP](https://modelcontextprotocol.io) Server。Claude Code、Cursor、Codex 等 Agent 可以直接列出多维表格和数据表、
查询和更新记录、发表评论、跟进变化，不需要为 REST API 另写适配器。

- 端点：`https://<你的 Sayrud 地址>/_/mcp`，Streamable HTTP。服务端无状态、只返回 JSON，不需要会话保持，反向代理也不用特别配置。
- 鉴权：以 `Authorization: Bearer sat_…` 发送 Sayrud 访问令牌，不接受网页登录会话，也没有 OAuth。

网页里的“多维表格”在 API 和工具中叫 project。

## 1. 获取令牌

建议使用 Bot，这样 Agent 做的事都会显示在它自己名下。

1. 在网页中打开 **设置 → 我的 Bot**，新建 Bot，选择权限范围，也可以限定能访问的多维表格和过期时间。
2. 复制令牌，它只显示这一次。
3. 打开要用的多维表格，点击 **分享**，把 Bot 加为协作者。“可查看”就能读取和评论，写记录需要“可编辑”。

Bot 的权限不会超过它的归属人。如果想让 Agent 以你自己的身份操作，改在 **设置 → 访问令牌** 新建令牌。

权限范围决定 Agent 能看到哪些工具：

| 权限范围 | 工具 |
| --- | --- |
| 读取 `read` | `list_projects`、`list_tables`、`list_members`、`get_table_schema`、`query_records`、`get_record`、`get_record_timeline`、`get_timeline_item`、`get_reference`，Bot 另有 `list_credentials` |
| 写入 `write` | `create_record`、`update_record`、`add_comment`，Bot 另有 `write_report`、`ask_question`、`close_question`、`send_http_request` |
| 事件 `events` | `read_events`、`get_event` |

各范围互不包含，多数 Agent 需要 `read` 和 `write`。

## 2. 配置客户端

下面的例子都从环境变量 `SAYRUD_TOKEN` 读取令牌，避免写进共享的文件：

```sh
export SAYRUD_TOKEN=sat_...
```

错误信息和摘要的语言由 `Accept-Language` 请求头决定，默认是简体中文。

### Claude Code

只给自己用：

```sh
claude mcp add --transport http sayrud https://sayrud.example.com/_/mcp --header "Authorization: Bearer $SAYRUD_TOKEN"
```

给整个仓库的协作者用，写在仓库根目录的 `.mcp.json`：

```json
{
  "mcpServers": {
    "sayrud": {
      "type": "http",
      "url": "https://sayrud.example.com/_/mcp",
      "headers": {
        "Authorization": "Bearer ${SAYRUD_TOKEN}"
      }
    }
  }
}
```

用 `claude mcp list` 查看是否连接成功。

### Cursor

写在项目的 `.cursor/mcp.json`，或对所有项目生效的 `~/.cursor/mcp.json`：

```json
{
  "mcpServers": {
    "sayrud": {
      "url": "https://sayrud.example.com/_/mcp",
      "headers": {
        "Authorization": "Bearer ${env:SAYRUD_TOKEN}"
      }
    }
  }
}
```

需要从已设置该环境变量的环境中启动 Cursor。

### Codex

```sh
codex mcp add sayrud --url https://sayrud.example.com/_/mcp --bearer-token-env-var SAYRUD_TOKEN
```

它会写入 `~/.codex/config.toml`：

```toml
[mcp_servers.sayrud]
url = "https://sayrud.example.com/_/mcp"
bearer_token_env_var = "SAYRUD_TOKEN"
```

### VS Code

VS Code 中的 GitHub Copilot 读取工作区根目录的 `.mcp.json`，与 Claude Code 用同一个文件，见上文。

### 其他客户端

支持 Streamable HTTP 并能设置请求头的客户端都可以使用，协议版本支持 2024-11-05 到 2026-07-28。

### 用 curl 检查

```sh
curl https://sayrud.example.com/_/mcp \
  -H "Authorization: Bearer $SAYRUD_TOKEN" \
  -H "Content-Type: application/json" \
  -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}'
```

## 工具

| 工具 | 用途 |
| --- | --- |
| `list_projects`、`list_tables`、`list_members` | 查项目和数据表的 UID、用户的 ID。 |
| `get_table_schema` | 数据表的字段、类型和选项。记录数据按字段 UID 作键，单选和多选的值是选项 UID。 |
| `query_records` | 筛选、排序、分页查询记录。筛选值 `@me` 表示令牌的用户，条件可以用 `or` 带上备选条件。 |
| `get_record` | 单条记录，值完整返回。 |
| `get_record_timeline` | 一条记录的评论和字段修改，合并在一条时间线里。 |
| `get_timeline_item` | 一条评论的全文，或一次修改的完整新旧值。 |
| `get_reference` | 用引用链接查询其他多维表格里一条记录的标题和阶段，见[与 Agent 协作](agents.zh-CN.md#依赖别的多维表格的任务)。 |
| `read_events`、`get_event` | 项目在某个游标之后发生的事，`mine` 表示只看与令牌的 Bot 有关的。不会等待新事件，需要长轮询时用 `GET /_/projects/{projectUID}/events`。 |
| `create_record`、`update_record` | 写记录。新建时没有传的字段取默认值；更新只改传入的字段，`null` 清空字段；限定由其他写入者填写的字段不能修改。 |
| `add_comment` | 在记录下评论或回复，`<@ID>` 提及成员。 |
| `write_report` | 汇报任务，仅供 Bot 使用，见 [Agent 任务](#agent-任务)。 |
| `ask_question`、`close_question` | 向人提出带选项的问题，仅供 Bot 使用，见 [提问](#提问)。 |
| `list_credentials`、`send_http_request` | 用自己看不到的凭据发送 HTTP 请求，仅供 Bot 使用，见 [用凭据发请求](#用凭据发请求)。 |

写入与网页和 REST API 走同一条路径：以令牌的用户记入修改历史和事件流，立即推送到打开的网页，并触发工作流和字段捷径。
工具不提供删除、修改字段和上传文件，需要时用 REST API。

### Agent 任务

在网页的新建菜单里用模板 **Agent 任务** 建一张表，就可以把工作交给 Agent：人新建任务并指派给 Bot，Bot 用 `write_report` 汇报：

| `status` | 什么时候用 | 任务的阶段 |
| --- | --- | --- |
| `progress` | Agent 还在继续做 | 工作中 |
| `waiting` | 要等别的事情发生，例如 CI 跑完 | 等待触发 |
| `ready` | 结果可以交给人看了 | 等待评审 |
| `blocked`、`failed` | 没有人介入就做不下去 | 受阻、失败 |
| `ended` | 任务结束，带 `outcome`：`completed`（默认）、`merged`、`closed`、`stopped`、`dropped` | 已结束 |

Report 是一条评论，同时更新任务的阶段、最新 Report、结局和结束时间。这些字段对人是锁定的，人在评论里答复。阶段的选项改名后 UID 不变：
`optQueued`、`optWorking`、`optAnswer`、`optReview`、`optBlocked`、`optFailed`、`optWaiting`、`optEnded`。

Agent 查询角色为 `agent` 的字段等于 `@me` 的任务，或读取 `addressed` 里有自己 ID 的事件，就能找到自己的工作。请使用有编辑权限的 Bot 的
令牌：个人访问令牌的身份是人，不能写 Report。

在表格里新建一行时，可能还没有输入标题就已经有了执行 Agent，所以没有任何文字的任务先不要动手。接下任务时，可以把谁提出的、能做到什么程度
写进角色为 `mandate` 的字段，方便大家核对。

工作期间请不时写一条 `progress` Report。超过两小时没有任何进展的任务算作停滞：表格上方会列出它，随模板创建的工作流会在评论里提醒发起人和
Agent；等人处理超过一天的任务也会这样提醒。最近一次进展的时间在角色为 `progress_at` 的字段里，提问和得到回答也算进展。

工作流也能把工作派发给 Agent，任何数据表的记录都可以：它写一条提到 Bot 的评论，Bot 收到的事件与平时被提及一样；Bot 在这条记录上写下
`ready`、`failed` 或 `ended` 的 Report 后，工作流继续执行。

### 提问

Agent 需要人拿主意才能继续时，用 `ask_question` 提问：一个问题、2 到 5 个选项，可以指定由谁回答、什么时候之前回答。问题固定显示在记录的
评论区顶部，看板卡片和表格行有标记，人点选项就能回答。同一条记录最多一个待回答的问题，新的会替换旧的。

答案是一条回复：Agent 会收到 `comment.created` 事件，`addressed` 里有它的 ID，`comment.answers` 里是选中的选项和补充文字；随后还有一个
`attention.resolved` 事件，供只关心状态的一方使用。不读事件流时，用 `get_timeline_item` 读这个问题，`status` 是 `pending`、`answered`、
`withdrawn` 或 `replaced`。

如果人用文字回复而没有点选项，问题仍是待回答。`close_question` 带上那条回复的 ID 表示已经得到答案，不带则撤回问题。待回答期间任务处于
"等待回答"，之后回到原来的阶段，期间写的 Report 到那时生效。

### 请求

Agent 负责的内容，人不直接改，而是提出请求：点任务上的按钮（**停止**、**重试**、**重新评估**），或把卡片拖到别的列。这时什么都还没有改变，
任务的 Agent 会收到 `record.action` 事件，`addressed` 里有它的 ID，`action` 说明请求什么：

```json
{ "type": "record.action", "recordUID": "rec…", "addressed": [4],
  "action": { "fieldUID": "fld…", "fieldLabel": "阶段", "actionUID": "actStop", "name": "停止" } }
```

拖动卡片时没有 `actionUID`，`action.value` 是那一列的选项。任务上会一直显示"已请求"，直到 Agent 改变阶段或在记录下评论；`progress` 状态的
Report 不算，它不说明 Agent 看到了请求。不打算照做时，评论说明原因。按钮在阶段字段的设置里配置，其他不允许人写的单选字段也可以有自己的按钮。

### 用凭据发请求

Agent 经常需要别的服务的令牌，但它看到的内容都可能出现在评论、日志或提示词里。把令牌留在多维表格里：管理员在 **项目凭据** 里新建
**HTTP 凭据**，填写它用于哪些域名和方法、哪些 Bot 可以使用。Agent 用 `list_credentials` 找到它，把请求交给 Sayrud：

```json
{ "credentialUID": "crd…", "tableUID": "tbl…", "recordUID": "rec…", "method": "POST",
  "url": "https://api.github.com/repos/acme/app/issues", "body": "{\"title\": \"登录很慢\"}", "idempotencyKey": "…" }
```

Sayrud 加上凭据、发出请求，返回 `status`、`headers` 和 `body`；服务在响应里回显的凭据会被替换成 `***`。需要注意：

- `recordUID` 是这个请求服务的任务。管理员能看到最近 180 天的每一次请求：哪个 Bot、哪个任务、什么地址。
- 不跟随重定向，`3xx` 和 `location` 原样返回，由你决定。
- 结果里有 `error` 表示请求已发出但没有收到完整的响应，对方可能已经处理，重发之前先确认。用同一个 `idempotencyKey` 重试只会得到同样的结果，
  不会再发一次。
- 这里的 `body` 最多 32 KiB，更长的带 `truncated`。REST API 最多返回 1 MiB：
  `POST /_/projects/{projectUID}/credentials/{credentialUID}/requests`。
- 内网地址需要系统管理员加入网络白名单，与工作流相同。

### 先摘要，按需展开

列表保持简短，避免占满模型的上下文。`query_records` 和写工具的返回中，超过 1 KiB 的值换成前 500 个字符和完整大小，放在 `truncated`
里，用 `get_record` 读取完整内容。时间线项和事件同样会截断并标记 `"truncated": true`，用 `get_timeline_item` 和 `get_event`
展开。传入 `fields` 可以只取需要的字段。

### 写入重试

每次写入都要带 `idempotencyKey`，每次用新的随机值。24 小时内以相同的键和参数再次调用，会返回第一次的结果并标记
`"replayed": true`，不会重复写入；相同的键用于不同的参数会报错。调用失败会释放键，改好参数后可以用同一个键再试。

客户端断开或超时后，写入会继续完成。在它完成之前重试，会得到“仍在处理中”的提示，稍后再试即可。

模型会按工具说明自己生成这个键。

### 调用频率

每个用户每分钟最多调用 120 次工具，名下所有令牌合计。超出后工具会返回错误，说明还要等多久。管理员可以在配置文件中用
`mcp.calls_per_minute` 调整，`0` 表示不限制。

## 排查问题

| 现象 | 原因 |
| --- | --- |
| HTTP 401 | 没有令牌，或令牌错误、过期、被吊销，或 Bot、归属人已停用。响应里会说明是哪一种。 |
| HTTP 429 | 这个地址提交的无效令牌太多，10 分钟后再试。 |
| 看不到某个工具 | 令牌缺少对应的权限范围。 |
| “该访问令牌不能访问这个多维表格” | 令牌限定了其他多维表格。 |
| “你没有该多维表格的访问权限” | 用户或 Bot 不是协作者。 |
| HTTP 400，提到 `Accept` | 客户端必须同时接受 `application/json` 和 `text/event-stream`。 |
| `GET` 返回 HTTP 405 | 正常现象，服务端不主动推送消息。 |
