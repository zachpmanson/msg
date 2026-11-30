# msg

An XMPP client CLI. Designed to give agents easy access to XMPP communications.

Supports:
- multi-user chats
- presence status
- read reciepts
- reactions
- file uploads
- whitelisting JIDs
- multiple accounts
- JSON structured output
- registering accounts on ejabberd API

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
