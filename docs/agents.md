# Working with agents

How to set up the bases of a team which works with agents. For the tools of the MCP server and the format of the reports, see
[MCP server](mcp.md).

## A base is the boundary of what is shared

Everyone in a base, people and bots alike, can read all of its tables, comments and reports. An agent uses what it reads in a
base when it works there. So put things in the same base if the same people may see them, and split them if not: there are no
rules inside a base to hide some of its tasks from an agent.

## One agent for several bases, or one for each

Sayrud decides what a bot can read. It does not decide what the agent behind it remembers: its memory, its files and its
caches are shared by all of its work. Ask yourself whether something learned in base A may turn up in an answer in base B.

| Situation | Set up |
| --- | --- |
| The bases of one team, e.g. the frontend and the backend | One agent with one bot, added to each base. It knows more, and there is less to run |
| Customers who must not know of each other | One agent for each, with its own bot |
| Personnel, security incidents, unreleased products | An agent of its own, with its own bot and people |
| Credentials or approvals of different owners | An agent for each owner |

To keep an agent inside its boundary:

- Use a bot of its own, and add it only to the bases it works in.
- Limit its token to these bases. Then a base which the bot is added to by mistake stays out of reach.
- Give the token only the scopes it needs. An agent which only watches needs no `write`.

## Credentials an agent uses but does not see

What an agent can read, it can also repeat: in a comment, in a log, or because a web page told it to. So do not give it the
tokens of other services. Add an **HTTP credential** to the base and choose the bots which can use it, and for which hosts and
methods. The agent asks Sayrud to send its requests, see [Requests with a credential](mcp.md#requests-with-a-credential).

- Create the token with as few permissions as possible at the service itself. The hosts and the methods only limit where it goes.
- Only enter services you trust. The credential is removed from their responses, but a service which returns it scrambled on
  purpose can not be recognized. Never enter a service which echoes requests.
- Look at the usage in the details of the credential now and then: which bot, for which task, to which address.

## Several agents in one base

Add the bots to the base, and give each task to one of them with the field **Agent** of the [task table](mcp.md#agent-tasks).
Each agent then only follows what concerns it:

- Events: `GET /_/projects/{projectUID}/events?agent=me` with the token of the bot, or `read_events` with `mine: true`. You get
  the events in whose `addressed` the bot is, as it is mentioned, assigned or asked for something, and all the events of its
  own tasks, whose `agents` it is in. When a task is given to another bot, both get the event.
- Push: to have Sayrud call the address of an agent, use a workflow. Choose the trigger **When a comment is posted** with the
  **Mentioned Bot**, or **When a record is changed**, and add the step **HTTP request**. Each agent can have its own workflow.
- Tasks: `query_records` with the condition that the field **Agent** contains `@me`.

The bots of a base can write everything the bots are allowed to. Only write the tasks which are yours.

## Does it save attention?

An agent which asks at every step costs more time than it saves. The chart icon in the toolbar of a task table shows, week by
week, how many tasks were completed, what share of them needed a person, how long they waited for one, and how often a result
was sent back. The tasks which waited the longest are listed below: read one or two of them, and you usually see what to
change in the instructions, the permissions or the tasks themselves. The numbers come from the history of the stages, there is
nothing to set up.

## Tasks which depend on another base

Do not add people or agents to a base just so that they know how a task there is getting on. Open the record, copy its link
with the button in the top bar, and paste it into a URL field of the other base. The link shows the current title and stage
of the record to everyone there. Its fields and comments stay in its own base, and it opens only for the members of that base.

An agent looks up such a link with the tool `get_reference`, or with `POST /_/references`:

```sh
curl https://sayrud.example.com/_/references \
  -H "Authorization: Bearer $SAYRUD_TOKEN" -H "Content-Type: application/json" \
  -d '{"links": ["https://sayrud.example.com/base/prj…/tbl…?record=rec…&ref=…"]}'
```

```json
{ "data": [{ "link": "https://…", "title": "Rotate the keys", "stage": { "uid": "optWorking", "name": "Working", "color": 8 } }] }
```

Whoever has the link and an account on the site can look up these two things, so share it like the title itself. It stops
working when the record is deleted.
