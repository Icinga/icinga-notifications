# Channel Wrapper

The channel wrapper lets you create a channel without writing a [channel plugin](10-Channels.md#writing-channel-plugins).
Instead, you describe the channel in a YAML file: the configuration options shown in Icinga Notifications Web,
and a command that is executed for each notification, e.g. `curl`, a mail client or a script of your own.

The wrapper takes care of the [channel plugin protocol](10-Channels.md#technical-channel-description).
It offers the configuration options to Icinga Notifications, validates the configuration set in Icinga Notifications
Web, and runs the command with its arguments and environment rendered from the channel configuration and the
notification.

## How It Works

A channel file is an executable YAML file in the [channels directory](03-Configuration.md#channels-directory),
starting with a [shebang](https://en.wikipedia.org/wiki/Shebang_(Unix)) line pointing to the channel wrapper.
When Icinga Notifications starts the channel, the operating system invokes the wrapper and passes it the path
of the channel file, which the wrapper then loads. For YAML, the shebang line is just a comment.

The channel wrapper is installed as `channel-wrapper` next to the channels directory, i.e. at
`/usr/libexec/icinga-notifications/channel-wrapper` or `/usr/lib/icinga-notifications/channel-wrapper`,
depending on the operating system conventions.

The file name of the channel file is the channel's type and name. It may only contain letters, digits, `_` and `-`.

!!! tip

    Consider naming your channel with a unique prefix, e.g. `x_pushover` instead of `pushover`
    to avoid naming clashes with future built-in Icinga Notifications channels.

### Exit Codes

The wrapper itself terminates early with one of the following exit codes if it can't run the channel at all:

| Exit Code | Meaning                                                                                                    |
| --------- | ---------------------------------------------------------------------------------------------------------- |
| 1         | The channel file can't be loaded, e.g. because it can't be read, isn't valid YAML or fails validation.     |
| 2         | The wrapper was started without a channel file, e.g. by running `channel-wrapper` directly without a path. |

In both cases, the wrapper writes the reason to stderr. These exit codes refer to the wrapper process and are
unrelated to the exit status of the channel's [command](#command), which only determines whether a single
notification was delivered successfully, see [Execution](#execution).

## Example

The following channel file sends notifications to [ntfy](https://ntfy.sh) via `curl`:

```yaml
#!/usr/libexec/icinga-notifications/channel-wrapper

config:
  - name: url
    type: string
    label:
      en_US: Topic URL
      de_DE: Topic-URL
    help:
      en_US: URL of the ntfy topic, e.g. https://ntfy.sh/my-alerts
    required: true
  - name: priority
    type: number
    label:
      en_US: Priority
      de_DE: Priorität
    help:
      en_US: Message priority from 1 (min) to 5 (max)
    default: 3

command:
  - /usr/bin/curl
  - --silent
  - --show-error
  - --fail
  - key: --header
    value: "Title: $summary$"
  - key: --header
    value: "Priority: $config.priority$"
  - key: --header
    value: "Tags: $incident.severity$"
    set_if: $incident.severity$ != ""
  - key: --data
    value: $body$
  - --
  - $config.url$
```

Save it as e.g. `x_ntfy` in the channels directory and make it executable:

```bash
chmod +x /usr/libexec/icinga-notifications/channels/x_ntfy
```

After restarting Icinga Notifications, the new channel type can be configured in Icinga Notifications Web.

This example works for public topics. Protected topics require an access token, which shouldn't be passed as a
command line argument, see [Secrets](#secrets) for how to pass it instead.

## Channel File Reference

A channel file consists of the three sections `config`, `environment` and `command`.
Only `command` is required. Errors in the file are reported in the Icinga Notifications log
when the channel is started.

### config

The `config` section lists the configuration options shown to the user in Icinga Notifications Web.
Each option has the same fields as an entry of the `config_attrs` returned by the
[`GetInfo` method](10-Channels.md#getinfo), which are described by the
[`ConfigOption` type](https://pkg.go.dev/github.com/icinga/icinga-go-library/notifications/plugin#ConfigOption).
Every option must have a `name` and a `label`. Names must be unique, including the names of child options, and
may only contain letters, digits, `_` and `-`, as they are referenced in macros as `$config.<name>$`.

When a channel is configured, the wrapper rejects unknown options and missing required options.
An empty string counts as missing. A required child option is only required if it's shown for the selected
value of its parent option. Unset optional options resolve to an empty string in [macros](#macros).

### environment

The `environment` section maps environment variable names to values, which may contain [macros](#macros):

```yaml
environment:
  API_TOKEN: $config.token$
  SEVERITY: $incident.severity$
```

Names must start with a letter or `_`, followed by letters, digits and `_`.
The command inherits the environment of Icinga Notifications, and these variables are added to it, overriding
inherited variables of the same name. Note that the executable of the [command](#command) is looked up in the
`PATH` of Icinga Notifications, so overriding `PATH` here only affects programs started by the command itself,
e.g. by a [shell](#using-a-shell).

### command

The `command` section is a list. Its first element is the executable to run, either an absolute path or a name
looked up in `$PATH`. Macros are not resolved in it.

!!! important

    The command is executed directly, not through a shell. Shell syntax such as pipes, globs, redirections or
    `$VARIABLE` expansion has no effect, and a single element like `curl -X POST` is treated as the name of the
    executable, not as a command line. If you need a shell, run it explicitly, see [Using a Shell](#using-a-shell).

Each of the remaining elements becomes one or more arguments, passed in the order they are defined.
An element is either a scalar (string, number or boolean) or a map with the following fields:

| Field  | Description                                                                                       |
| ------ | ------------------------------------------------------------------------------------------------- |
| key    | **Optional.** A literal argument, typically a flag like `--priority`. Macros are not resolved.    |
| value  | **Optional.** An argument following the key, which may contain [macros](#macros).                 |
| set_if | **Optional.** A [condition](#conditions). If it's false, neither key nor value are passed at all. |

At least one of `key` and `value` is required. For example, the following elements

```yaml
command:
  - /usr/bin/notify
  - --verbose
  - key: --priority
    value: $config.priority$
    set_if: $config.priority$ >= 3
  - --
  - $contact.full_name$
```

result in `/usr/bin/notify --verbose --priority 4 -- 'Jane Doe'` for a priority of 4,
and in `/usr/bin/notify --verbose -- 'Jane Doe'` if the priority is unset or lower than 3.

A value is always passed as a single argument after resolving its macros, even if it contains spaces.
A value that resolves to an empty string, e.g. because it references an unset optional option, is passed
as an empty argument. Use `set_if` to omit such arguments entirely.

!!! info

    Positional arguments resolving to text starting with `-` are interpreted as options by most commands, which
    can be abused to inject options. Add a `--` element before them, as in the example above, if your command
    supports it: it marks the end of options, so all following arguments are treated as positional arguments.

## Macros

Values in `environment` and `command` may contain macros such as `$config.url$`, which are replaced
for each notification. A macro references a value by its dot-separated path:

- `$config.<name>$` refers to the channel configuration option `<name>`.
- Any other path refers to a field of the [notification payload](10-Channels.md#notification-payload),
  e.g. `$summary$`, `$body$`, `$object.name$`, `$object.tags.host$`, `$incident.severity$` or
  `$contact.full_name$`. Array elements are referenced by their index, starting at 0,
  e.g. `$contact.addresses.0.address$`. The payload's `state` is not available to macros.

Use `$$` for a literal `$` sign.

Times such as `$incident.started_at$` are formatted according to [RFC 3339](https://www.rfc-editor.org/rfc/rfc3339)
without fractional seconds, e.g. `2026-11-27T10:40:00Z`. Booleans resolve to `true` or `false`, and numbers of the
channel configuration resolve exactly as configured, e.g. `3` or `1.5`.

Macros resolve to an empty string for values that are not set in a particular notification:

- `null` values and anything below them. Notifications without an incident have `incident` set to `null`,
  so `$incident.severity$` and all other incident fields resolve to an empty string for them.
- Optional fields, e.g. `$incident.managed_by$` for incidents without a manager or `$incident.recovered_at$`
  for incidents that aren't recovered.
- Object tags the object doesn't have, e.g. `$object.tags.service$` for Icinga 2 hosts.
- Array indexes beyond the end of the array, e.g. `$contact.addresses.0.address$` for contacts without an address
  of the channel's type.

A macro referencing a field that doesn't exist, e.g. due to a typo, fails the notification with an error,
even if the value it is below is `null`. So does a macro referencing an object or an array instead of a single value.

## Conditions

A `set_if` condition is either a single operand or a single comparison.

A single operand is true unless it resolves to an empty string, `false` (case-insensitive) or a number equal to zero.
A leading `!` negates it:

```yaml
set_if: $config.verbose$
set_if: "!$incident.muted$"
```

!!! important

    Conditions starting with `!` must be quoted in YAML, as `!` introduces a YAML tag otherwise.

A comparison has the form `<operand> <operator> <operand>`, using one of the operators `==`, `!=`, `<`, `<=`, `>`
and `>=`. If both operands are numbers, they are compared numerically, so `1.0 == 1` is true. Otherwise, `==` and
`!=` compare the operands as strings, case-sensitively. The ordering operators `<`, `<=`, `>` and `>=` require
numeric operands and cause the notification request to fail otherwise. An operand referencing an empty value,
e.g. an unset option or a value that isn't set in the notification (see [Macros](#macros)), is an exception to
that: it never satisfies these operators, so both `$config.priority$ < 3` and `$config.priority$ >= 3` evaluate
to false if the priority isn't set.

Operands may contain macros and text and may be wrapped in single or double quotes. Quotes are needed to compare
against an empty string or text containing operator characters:

```yaml
set_if: $config.mode$ != ""
set_if: $incident.severity$ == critical
set_if: '$summary$ == "a < b"'
```

Combining conditions with `&&` or `||`, chained comparisons, and negating a comparison are not supported.
Instead of negating a comparison, use the opposite comparison, e.g. `$a$ != 1` instead of `!$a$ == 1`, or
`$a$ >= 3` instead of `!$a$ < 3`. Note that the latter isn't strictly the same if `$a$` is empty, as both
`$a$ < 3` and `$a$ >= 3` are false then.

## Execution

The command is started for each notification and must finish within 30 seconds, otherwise it is killed together
with all processes it started, e.g. by a shell or a script. A notification counts as delivered if the command
exits with status 0. Otherwise, the notification fails, and the error stored in the notification history includes
the command's output (stdout and stderr), truncated to 4 KiB. Commands should therefore write meaningful error
messages and exit with a non-zero status on failure, e.g. `curl --fail --silent --show-error`.

### Secrets

Command line arguments are visible to all users on the same host, e.g. via `ps`. Pass secrets such as API tokens
via the [environment](#environment) instead, and use options of type `secret` for them, so that Icinga Notifications
Web doesn't display them. Keep in mind that the command output becomes part of the notification history,
so the command shouldn't print any secrets either.

As the command is not run through a shell, environment variables are not expanded in its arguments. The command
itself has to read the secret from its environment, which many tools don't support. In that case, use a script
or a shell, see below.

### Using a Shell

!!! warning

    Running a shell exposes your system to **remote code execution** if done wrong. Notification values such as
    summaries, messages, object names and tags originate from monitored sources and users, i.e. anyone who can
    influence a check output or an event can control them. If such a value ends up in shell code, it is executed
    with the privileges of Icinga Notifications. Before using a shell, make sure you are familiar with its quoting
    and expansion rules, and prefer running commands directly whenever possible.

To use shell features such as variable expansion, run a script or a shell explicitly. Pass all dynamic values to it
via environment variables, and never via macros in the shell code itself: macros are resolved before the shell runs,
so a resolved value such as an incident summary containing `"; rm -rf ~; "` would be executed as shell code.

The following extends the [example](#example) to protected ntfy topics:

```yaml
config:
  # ... the options of the example, plus:
  - name: token
    type: secret
    label:
      en_US: Access Token
      de_DE: Zugangstoken
    required: true

environment:
  NTFY_URL: $config.url$
  NTFY_TOKEN: $config.token$
  NTFY_TITLE: $summary$
  NTFY_PRIORITY: $config.priority$
  NTFY_MESSAGE: $body$

command:
  - /bin/sh
  - -c
  - >-
    curl --silent --show-error --fail
    --header "Authorization: Bearer $$NTFY_TOKEN"
    --header "Title: $$NTFY_TITLE"
    --header "Priority: $$NTFY_PRIORITY"
    --data "$$NTFY_MESSAGE"
    -- "$$NTFY_URL"
```

!!! important

    Shell variables must be written as `$$NAME` in the channel file, as a single `$` starts a [macro](#macros).
    `$NAME` without a closing `$` is rejected when loading the channel file, and `$NAME$` would be resolved as a
    macro. Also, always quote shell variables, e.g. `"$$NTFY_MESSAGE"`, so that the shell doesn't split their
    values into multiple arguments.

The token still ends up in the arguments of `curl`, though, as the shell expands it before running `curl`.
To avoid that, let the shell write it to the standard input of `curl` instead, which reads headers from it with
`--header @-`. As `printf` is a shell builtin, the token doesn't appear in the arguments of any process:

```yaml
command:
  - /bin/sh
  - -c
  - >-
    printf 'Authorization: Bearer %s\n' "$$NTFY_TOKEN" |
    curl --silent --show-error --fail
    --header @-
    --header "Title: $$NTFY_TITLE"
    --header "Priority: $$NTFY_PRIORITY"
    --data "$$NTFY_MESSAGE"
    -- "$$NTFY_URL"
```
