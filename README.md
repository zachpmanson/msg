# msg

An XMPP client CLI. Designed to give agents easy access to XMPP communications.

Supports:
- multi-user chats
- presence status
- read reciepts
- reactions and replies
- threads
- file uploads
- whitelisting JIDs
- multiple accounts
- JSON structured output
- registering accounts on ejabberd API

## CLI help

Run `msg --help` for the command list or `msg room --help` for room-specific
help (`-h` also works). Help does not read account configuration or connect,
even with `--as <account>` present.

`send` and `room` treat everything after `--` as literal arguments. For example,
`msg room -- --help` **sends** the text `--help` to the configured room. Put
options such as `--as`, `--thread` and `--reply` before `--`.

## Threads, replies and message IDs

`msg check` shows a message's thread and, in a room, the ID the room gave it:

```
[2026-12-01T14:11:25Z] lobby@muc.example/alice [thread 1733040000.123456] [sid 1796134285143309]: hello
```

- `[thread …]` is the message's `<thread>` ([RFC 6121 §5.2.5](https://www.rfc-editor.org/rfc/rfc6121#section-5.2.5)),
  with ` parent …` when it has one. Bridges such as
  [slackjaw](https://github.com/zachpmanson/slackjaw) set it to the Slack
  thread. Send into a thread with `--thread <id>` on `msg send`, `msg room`,
  `msg send-file` and `msg room-file`.
- `[sid …]` is the room's `<stanza-id>` ([XEP-0359](https://xmpp.org/extensions/xep-0359.html)).
  It is only recorded when the room itself set it, which needs message
  archiving (MAM) on the room. Room reactions and replies reference this ID,
  not the sender's `id`, as XEP-0444 and XEP-0461 require.
- `msg react <emoji> --room` reacts to the latest room message by its sid,
  falling back to its `id`. `--id <sid or id>` picks a message instead.
- `msg room --reply <sid or id> "<text>"` (or `msg send --reply`) replies
  ([XEP-0461](https://xmpp.org/extensions/xep-0461.html)) to that inbox
  message. The reply quotes it for clients without reply support
  ([XEP-0428](https://xmpp.org/extensions/xep-0428.html)) and joins its
  thread unless `--thread` is given.

The inbox JSON adds `thread`, `thread_parent` and `stanza_id` only when a
message has them.

## Account passwords

In `config.json`, each account can set either `password` or `passwordFile`:

```json
{
  "accounts": {
    "default": {
      "jid": "bot@example.org",
      "passwordFile": "/run/secrets/msg-password"
    }
  }
}
```

`passwordFile` must point to a readable regular file containing the password
itself, not a dotenv or JSON file. Relative paths are resolved beside the
configuration file (including when `MSG_CONFIG` sets its location). Symlinks
are supported. One trailing LF or CRLF is removed; other whitespace is kept.
An empty result or two non-empty password fields is an error. Only the selected
account's password file is read; account aliases, inline passwords and legacy
`.env` configs still work. Keep the password file readable only by the users or
services that need it.

## Follow incoming messages

With `msg listen` already running for the same account, run:

```sh
msg --as my-account check --follow | jq --unbuffered -c .
```

Follow starts at the end of the inbox, ignoring existing messages and any
record already in progress. It checks for new data every 100 ms and writes
one JSON object per complete inbox record without waiting for more records.
This uses the listener’s JSONL format, including IDs, reactions and attachment
fields when present. If the inbox does not yet exist, follow waits for it and
reads it from the beginning. It drains an old file before switching to a
replacement and starts at the beginning on replacement or detected truncation.
Incomplete records are never emitted or joined across files. A malformed
complete record or one larger than 1 MiB stops the stream with an error on stderr.

Follow does not read or advance the one-shot cursor, send receipts, change
presence, or start a listener. `--since` and `--in` are not supported in this
mode; `--no-receipt` is redundant. Press Ctrl-C to stop. Plain `msg check`
is unchanged.
