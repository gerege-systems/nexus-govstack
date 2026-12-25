# Workflow

[Монгол](README.md) · **English**

GovStack's Workflow building block. A process, such as the path of a permit from the
application to the decision, is drawn in BPMN 2.0 and published. The block then runs it: asks
people, calls other systems, waits for messages and for time to pass, and shows where every
case stands. Keys, webhooks and the common settings are those of every block:
[Building blocks](../../docs/BLOCKS.en.md).

## Run it

```sh
createdb workflow
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/workflow?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
go run . key add -name "Process office" -can workflow.design,workflow.run,workflow.manage,webhooks
go run . key add -name "Service portal" -can workflow.run,workflow.tasks
go run .
```

| Permission | What for |
| --- | --- |
| `workflow.design` | Draw and publish processes, connections and triggers: `/processes`, `/v1/processes`, `/v1/connections`, `/v1/triggers` |
| `workflow.run` | Find and start processes, see how instances are doing, stop them, send messages and signals: `/processes`, `/instances`, `/v1/messages`, `/v1/signals` |
| `workflow.tasks` | Tasks, on behalf of a person: `/v1/tasks` |
| `workflow.manage` | Look into any instance, repair it, suspend it, read the log: `/v1/overview`, `/v1/instances`, `/v1/log` |
| `workflow.people` | People and groups by SCIM 2.0: `/scim/v2` |
| `webhooks` | Events: `instance.changed`, `task.created` |

| Setting | What for |
| --- | --- |
| `WORKFLOW_TIME_ZONE` | The time zone of cron lines, and of dates without one, such as `Asia/Ulaanbaatar`. UTC, when it is left out |

All of it is also on the block's page, which opens as a tab of the platform: the designer, the
overview, instances with their picture, tasks, triggers, connections, people and the log.

## Draw a process

On the page, choose *Шинэ процесс* and draw, or start from a `.bpmn` file of another tool.
A system sends the file itself, and it is published at once:

```sh
jq -Rs '{name: "Building permit", processBody: [{code: "bpmn", value: .}]}' permit.bpmn |
  curl https://workflow.example.mn/processes -H "Authorization: Bearer $KEY" --data-binary @-
```

BPMN says what comes after what. What it leaves open is in an extension of ours, which the designer
writes and other tools keep:

```xml
<definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL"
             xmlns:nexus="https://github.com/govstack-mn/nexus-govstack/bpmn">
  <process id="permit" name="Building permit" isExecutable="true">
    <startEvent id="asked">
      <extensionElements><nexus:field name="area" type="number" required="true"/></extensionElements>
    </startEvent>
    <sequenceFlow id="f1" sourceRef="asked" targetRef="look"/>
    <userTask id="look" name="Look at it">
      <extensionElements>
        <nexus:task groups="clerks" due="P3D"/>
        <nexus:field name="good" title="Can it be built?" type="yes-no" required="true"/>
      </extensionElements>
    </userTask>
    <sequenceFlow id="f2" sourceRef="look" targetRef="which"/>
    <exclusiveGateway id="which" default="f4"/>
    <sequenceFlow id="f3" sourceRef="which" targetRef="record">
      <conditionExpression>good &amp;&amp; area &lt; 500</conditionExpression>
    </sequenceFlow>
    <sequenceFlow id="f4" sourceRef="which" targetRef="refused"/>
    <serviceTask id="record" name="Write it into the register">
      <extensionElements>
        <nexus:call connection="registries" method="POST" path="/data/permits/latest/create" retries="5">
          <nexus:body>({write: {content: {Area: area}}})</nexus:body>
        </nexus:call>
        <nexus:output name="number" value="response.body.content.Number"/>
      </extensionElements>
    </serviceTask>
    <sequenceFlow id="f5" sourceRef="record" targetRef="granted"/>
    <endEvent id="granted"/>
    <endEvent id="refused"/>
  </process>
</definitions>
```

What runs:

| | |
| --- | --- |
| Activities | user, service, script, business rule, send, receive, manual and plain tasks, embedded sub-process, event sub-process, transaction, call activity, and loops of any task or sub-process: over a list, or as long as a condition holds |
| Gateways | exclusive, inclusive, parallel, event-based |
| Events | start, end, intermediate and boundary (also those that do not interrupt), for timers, messages, signals, conditions, errors, escalation, compensation, cancel, links and terminate |
| Only drawn | pools, lanes, data objects and stores, groups, annotations, message flows |

A file with anything else, such as an ad-hoc sub-process, a complex gateway or an event of
several kinds, is refused with the name of what the engine does not run. So is a draft with a
mistake in it: `POST /v1/check` lists them without saving anything.

Conditions, scripts and values are JavaScript. A process's values are there by their names,
and as `vars.name` when one may be missing. A script changes them through `vars`. It has no access to files,
the network or the machine. It ends after a second or 256 MB, which the block looks at between
the script's steps. A regular expression stops after a second by itself, and texts of more than
4 MB are not repeated, joined or split. Something else that does very much in one step, such as
filling a list of hundreds of millions of items, writing lists that are nested hundreds of
thousands deep, or replacing many matches of a pattern that looks ahead in a long text, is not
stopped: it holds up its worker, or ends the copy of the block when the memory is used up.
So give `workflow.design` only to those who are trusted with the block, and its container a limit of memory.

A published version does not change. Instances finish by the version that they began with.

What the rarer elements do here:

- **Business rule task.** A table of rules, such as of fees or of who is entitled. The first one
  that holds gives its values, and the log says which it was. When none does, it is the error
  `NO_RULE`. In BPMN a rule is
  `<nexus:rule when="area &lt; 100"><nexus:set name="fee" value="0"/></nexus:rule>`. Decision tables
  in DMN files are not read.
- **Event sub-process.** For what can happen at any step: an application is withdrawn, or everything
  is late. It ends the rest of what it is in, or with `isInterrupting="false"` goes on beside
  it, as often as its event comes. It starts by a timer, message, signal, condition, error or
  escalation. The key of a message is worked out when the process or sub-process around it begins.
- **Condition.** It is looked at each time that a value changes, and comes when it becomes true.
  Time alone does not make it come: that is what timers are for. One that names a value which is not
  there yet does not hold, and one that goes past a limit of scripts is not looked at again until
  somebody changes the values by hand. A process cannot start by a condition.
- **Escalation.** Tells whoever is responsible without ending the work. It is caught within one
  process, by the edge of a sub-process or an event sub-process, and nobody has to.
- **Compensation.** An association leads from the compensation event of a step to what undoes it, such as
  a refund. A compensation event in the process then undoes one step, or all that are over, the
  last one first, and waits for that. A round of a loop is undone with its own values. A process that
  was called is not undone by itself: give the call activity something that undoes it.
- **Transaction.** A sub-process that undoes what it did when it ends in a cancel event, and
  goes on from the cancel event on its edge. It holds no lock in any other system.
- **Loop by a condition.** `loopCondition` is looked at after each round, or with
  `testBefore="true"` before the first one too, and `loopMaximum` says how many there are at most.
- **Link.** Goes on where the same name is caught in the same process or sub-process.

## Run a process

```sh
curl https://workflow.example.mn/processes/permit/start -H "Authorization: Bearer $KEY" \
  -d '{"processStartedBy": "bat", "values": {"area": 120}}'
```

- The answer is 201 with the instance's `id` at once. `?wait=30` waits up to 50 seconds for the end:
  200 with the values, or 202 when it is not over by then.
- With an `Idempotency-Key` header, asking twice starts one instance.
- `X-WorkflowBB-User` names the person at the calling system, and `Information-Mediator-Client`
  their organization. Both are kept in the log.
- `GET /instances/{id}` says how it is doing. Its values are only for the system that started it.

A process also starts by itself: at a time or in a cycle (`0 9 * * 1-5`, `R/PT1H`), after another
process that was completed or failed (`/v1/triggers`), and by a message or a signal that its start
event names. What was missed while a process was off is not made up for. When processes start each
other 50 times in a row, the next one is not started. One that runs for more than an hour before
it starts the next by a message or a signal does not count for that.

## People

A user task is for a group, one person, or anybody. The portal asks on behalf of whoever is
signed in there, and answers for having the right person:

```sh
curl https://workflow.example.mn/v1/tasks -H "Authorization: Bearer $PORTAL" -H 'X-WorkflowBB-User: bat'
curl https://workflow.example.mn/v1/tasks/$TASK/complete -H "Authorization: Bearer $PORTAL" -H 'X-WorkflowBB-User: bat' \
  -d '{"values": {"good": true}}'
```

People and their groups come by SCIM 2.0, the standard by which identity management systems such
as OpenIAM provision, or are added on the page. A process can be limited to the groups that may start it.

## Other systems and other processes

- A service task calls a *connection*: an https address with the headers that carry its key.
  The key is kept encrypted and never shown. A call that fails is made again after 10
  seconds, then 20, and so on, as often as `retries` says, with the same `Idempotency-Key`.
- A message goes to the one instance that waits for its name and key. One sent by a process
  is kept for a week for whoever is not waiting yet. One from outside
  (`POST /v1/messages`) is kept as long as `keepSeconds` says. A signal goes to everybody.
- With a connection, a message goes to another organization: through the
  [Messaging](../messaging/README.en.md) block, or to the other side's `/v1/messages` through the
  Information Mediator.

## When something goes wrong

An error goes to the boundary event that is there for its code (`HTTP_404`, `CALL_FAILED`,
`SCRIPT`, or one that a script throws: `throw {code: 'POOR'}`), then to those around it. If there is
none, the instance stops there as `failed` and waits for somebody: they put right its values
or the connection, and try again or skip the step. Only a process that ends in an error
event of its own is over.

`GET /v1/overview` shows how much runs, is stuck or late. `healthy` is false when something should
have been done five minutes ago.

## Several copies

Run as many copies as needed on one database. Each step is one transaction, and what one
copy has taken no other does. A call to another system is the exception that no engine can
close: if a copy dies after the call and before the answer is written, the call is made again
with the same `Idempotency-Key`.

## What it keeps

Values of instances, tasks, messages, people's names and addresses, and connections' headers are
encrypted with the block's key (`BLOCK_SECRET`). User names, groups, the names of
elements and the text of errors are not. The log says who did what and when, for whom and from which
organization, has no values, and can only be added to. An ended instance is kept for as many days as its process says.

The whole API is at `/openapi.json`. The addresses under `/processes` and `/instances` are
GovStack's Workflow API. 6 of its 18 scenarios pass, and the other 12 cannot pass anywhere:
[why](../../docs/GOVSTACK.en.md#workflow).
