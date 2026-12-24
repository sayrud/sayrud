# MCP server

[简体中文](mcp.zh-CN.md)

Sayrud has a built-in [MCP](https://modelcontextprotocol.io) server. An agent such as Claude Code, Cursor or Codex can
list bases and tables, query and update records, post comments, and follow what changes, without an adapter for the REST
API.

- Endpoint: `https://<your Sayrud host>/_/mcp`, Streamable HTTP. It is stateless and answers in JSON, so it needs no
  sticky sessions and no special reverse proxy settings.
- Authentication: a Sayrud access token as `Authorization: Bearer sat_…`. Browser sessions and OAuth are not accepted.

A base in the web app is a *project* in the API and the tools.

## 1. Get a token

Use a bot, so that everything the agent does shows up under its own name.

1. In the web app, open **Settings → My bots** and create a bot. Choose its scopes, and optionally the bases it is
   limited to and an expiration date.
2. Copy the token, it is shown only once.
3. Open the base, click **Share**, and add the bot as a collaborator. "Can view" is enough to read and comment, writing
   records takes "Can edit".

A bot can never do more than its owner. To act as yourself, create a token under **Settings → Access tokens** instead.

The scopes decide which tools the agent sees:

| Scope | Tools |
| --- | --- |
| `read` | `list_projects`, `list_tables`, `list_members`, `get_table_schema`, `query_records`, `get_record`, `get_record_timeline`, `get_timeline_item`, `get_reference`, and for bots `list_credentials` |
| `write` | `create_record`, `update_record`, `add_comment`, and for bots `write_report`, `ask_question`, `close_question`, `send_http_request` |
| `events` | `read_events`, `get_event` |

No scope includes another. Most agents need `read` and `write`.

## 2. Configure the client

The examples read the token from the environment variable `SAYRUD_TOKEN`, so that it stays out of shared files:

```sh
export SAYRUD_TOKEN=sat_...
```

Error messages and summaries follow the `Accept-Language` header and default to Simplified Chinese. The examples ask for
English where the client can send headers.

### Claude Code

For yourself:

```sh
claude mcp add --transport http sayrud https://sayrud.example.com/_/mcp --header "Authorization: Bearer $SAYRUD_TOKEN" --header "Accept-Language: en"
```

Or for everyone working on a repository, in `.mcp.json` at its root:

```json
{
  "mcpServers": {
    "sayrud": {
      "type": "http",
      "url": "https://sayrud.example.com/_/mcp",
      "headers": {
        "Authorization": "Bearer ${SAYRUD_TOKEN}",
        "Accept-Language": "en"
      }
    }
  }
}
```

`claude mcp list` shows whether it connects.

### Cursor

`.cursor/mcp.json` in the project, or `~/.cursor/mcp.json` for all projects:

```json
{
  "mcpServers": {
    "sayrud": {
      "url": "https://sayrud.example.com/_/mcp",
      "headers": {
        "Authorization": "Bearer ${env:SAYRUD_TOKEN}",
        "Accept-Language": "en"
      }
    }
  }
}
```

Start Cursor from an environment that has the variable.

### Codex

```sh
codex mcp add sayrud --url https://sayrud.example.com/_/mcp --bearer-token-env-var SAYRUD_TOKEN
```

This writes to `~/.codex/config.toml`:

```toml
[mcp_servers.sayrud]
url = "https://sayrud.example.com/_/mcp"
bearer_token_env_var = "SAYRUD_TOKEN"
```

### VS Code

GitHub Copilot in VS Code reads the same `.mcp.json` at the root of the workspace as Claude Code, see above.

### Other clients

Any client that speaks Streamable HTTP and can send a header works. Protocol versions 2024-11-05 to 2026-07-28 are
supported.

### Check with curl

```sh
curl https://sayrud.example.com/_/mcp \
  -H "Authorization: Bearer $SAYRUD_TOKEN" \
  -H "Content-Type: application/json" \
  -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}'
```

## Tools

| Tool | What it does |
| --- | --- |
| `list_projects`, `list_tables`, `list_members` | Find the UIDs of projects and tables, and the IDs of users. |
| `get_table_schema` | Fields of a table with their types and select options. Record data is keyed by field UID, and select values are option UIDs. |
| `query_records` | Filter, sort and page through records. `@me` in a filter is the user of the token, and `or` adds alternatives to a condition. |
| `get_record` | One record with complete values. |
| `get_record_timeline` | Comments and field changes of a record in one timeline. |
| `get_timeline_item` | Full text of a comment, or the complete old and new values of a change. |
| `get_reference` | Title and stage of a record in another base, by a link to it. See [Working with agents](agents.md#tasks-which-depend-on-another-base). |
| `read_events`, `get_event` | What happened in a project after a cursor; with `mine` only what concerns the bot of the token. It does not wait for new events; to long-poll, use `GET /_/projects/{projectUID}/events`. |
| `create_record`, `update_record` | Write records. A new record takes the default values of the fields left out, and an update changes only the fields it is given, and `null` clears one. A field limited to other writers can not be changed. |
| `add_comment` | Comment on a record or reply. `<@ID>` mentions a member. |
| `write_report` | Report on a task, only for bots. See [Agent tasks](#agent-tasks). |
| `ask_question`, `close_question` | Ask people a question with options to choose from, only for bots. See [Questions](#questions). |
| `list_credentials`, `send_http_request` | Send HTTP requests with credentials you never see, only for bots. See [Requests with a credential](#requests-with-a-credential). |

Writes go through the same path as the web app and the REST API: they appear in the history and the event stream under
the user of the token, reach open browsers at once, and trigger workflows and field shortcuts. The tools do not delete
anything, change fields or upload files; use the REST API for that.

### Agent tasks

Create a table from the template **Agent tasks** in the web app to give work to agents. A person adds a task and assigns it to
a bot, and the bot reports on it with `write_report`:

| `status` | When | Stage of the task |
| --- | --- | --- |
| `progress` | The agent goes on working | Working |
| `waiting` | Nothing to do until something else happens, such as a CI run | Waiting for a trigger |
| `ready` | The result is ready for a person | Awaiting review |
| `blocked`, `failed` | The agent can not go on without a person | Blocked, Failed |
| `ended` | The task is over, with an `outcome`: `completed` (default), `merged`, `closed`, `stopped` or `dropped` | Ended |

A report is a comment, and it updates the stage, the latest report, the outcome and the end time of the task in the same
step. Those fields are locked for people, who answer in the comments instead. The option UIDs of the stage do not change when
the options are renamed: `optQueued`, `optWorking`, `optAnswer`, `optReview`, `optBlocked`, `optFailed`, `optWaiting` and
`optEnded`.

To find its work, an agent queries the tasks whose field with the role `agent` is `@me`, or reads the events with its ID in
`addressed`. Use the token of a bot with the editor role: a personal token acts as a person, who can not write reports.

A row added in the grid can have an agent before anyone has typed its title, so leave a task alone until it has some text. When
you take one up, you can write who asked for it and how far you may go into the field with the role `mandate`, for everyone to
check.

Send a report of `progress` from time to time while you work. A task without any for two hours counts as stalled: it is listed
above the table, and a workflow created with the template reminds the requester and the agent in a comment. A task which has
waited for a person for a day is brought up the same way. The time of the last progress is in the field with the role
`progress_at`; asking a question and getting its answer count as progress too.

Workflows give work to agents as well, on the records of any table: a comment mentions the bot, which gets it like any other
mention, and the workflow goes on after the first report of `ready`, `failed` or `ended` on that record.

### Questions

When an agent can not go on without a decision, it asks with `ask_question`: one question, 2 to 5 options, and optionally who
should answer and by when. The question is pinned in the comments of the record and marked on the boards and the rows, and
someone answers with a click. A record has one pending question at most, a newer one replaces it.

The answer is a reply. The agent gets it as a `comment.created` event with its ID in `addressed`, and `comment.answers` has the
options chosen and the text. An `attention.resolved` event follows for those who only care about the state. Without the
events, `get_timeline_item` on the question returns its `status`: `pending`, `answered`, `withdrawn` or `replaced`.

If someone replies with a text instead of an option, the question stays pending. `close_question` with the ID of that reply
marks it as answered, and without one withdraws the question. A task waits in the stage Awaiting answer and goes back to its
previous stage afterwards; reports written meanwhile take effect then.

### Requests

People do not change what the agents write, they ask for it: with the buttons of a task (**Stop**, **Retry**, **Evaluate again**), or by
dragging its card to another column. Nothing changes yet. The agent of the task gets a `record.action` event with its ID in
`addressed`, and `action` tells what is asked for:

```json
{ "type": "record.action", "recordUID": "rec…", "addressed": [4],
  "action": { "fieldUID": "fld…", "fieldLabel": "Stage", "actionUID": "actStop", "name": "Stop" } }
```

A dragged card has the option of the column in `action.value` instead of `actionUID`. The task shows the request until the agent
changes its stage or comments on it; reports of `progress` do not count, as they do not tell that the request was seen. When the
agent will not do it, it comments why. The buttons are set in the settings of the stage field, and any single-select field that
people can not write can have its own.

### Requests with a credential

An agent often needs a token of another service, but whatever it sees may end up in a comment, a log or a prompt. Keep the
token in the base instead: a manager adds an **HTTP credential** under **Project credentials**, with the hosts and the methods it is for
and the bots which can use it. The agent finds it with `list_credentials` and passes the request:

```json
{ "credentialUID": "crd…", "tableUID": "tbl…", "recordUID": "rec…", "method": "POST",
  "url": "https://api.github.com/repos/acme/app/issues", "body": "{\"title\": \"Login is slow\"}", "idempotencyKey": "…" }
```

Sayrud adds the credential, sends the request and returns `status`, `headers` and `body`; the credential is replaced by `***`
wherever the service repeats it. A few things to know:

- `recordUID` is the task you do it for. The managers see every request of the last 180 days with its bot, task and address.
- Redirects are not followed. You get the `3xx` with its `location`, and decide yourself.
- A result with `error` was sent but not answered completely. The service may have carried it out, so check before you send it
  again. A retry with the same `idempotencyKey` returns the same result and sends nothing.
- `body` has at most 32 KiB here, longer ones are marked with `truncated`. The REST API returns up to 1 MiB:
  `POST /_/projects/{projectUID}/credentials/{credentialUID}/requests`.
- Private addresses need the network allowlist of the system administrator, like the workflows.

### Summaries first, details on demand

Lists stay small so that they do not fill the context of the model. In `query_records` and in the results of the write
tools, a value larger than 1 KiB is replaced by its first 500 characters and its size under `truncated`; `get_record`
returns it in full. Timeline items and events are shortened in the same way and marked `"truncated": true`, read them
with `get_timeline_item` and `get_event`. Pass `fields` to get only the fields you need.

### Retrying writes

Every write takes an `idempotencyKey`, a new random value for each write. Repeating a call with the same key and the same
arguments within 24 hours returns the first result with `"replayed": true` and writes nothing. The same key with other
arguments is an error. A call that fails frees its key, so it can be corrected and sent again.

A write goes on when the client disconnects or times out. Until it is done, a retry is told that it is still being
processed; try again a moment later.

Models generate the key themselves, following the description of the tools.

### Rate limit

A user can make 120 tool calls per minute, all of its tokens together. Beyond that the tools answer with an error saying
how long to wait. Administrators change the limit with `mcp.calls_per_minute` in the configuration file, `0` turns it off.

## Troubleshooting

| Symptom | Cause |
| --- | --- |
| HTTP 401 | The token is missing, wrong, expired or revoked, or the bot or its owner is disabled. The response says which. |
| HTTP 429 | Too many invalid tokens from this address, wait 10 minutes. |
| A tool is missing | The token lacks its scope. |
| "The access token cannot access this base" | The token is limited to other bases. |
| "You do not have access to this base" | The user or the bot is not a collaborator of the base. |
| HTTP 400 about `Accept` | The client must accept both `application/json` and `text/event-stream`. |
| HTTP 405 for `GET` | Expected: the server does not push messages. |
