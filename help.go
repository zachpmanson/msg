package main

import (
	"fmt"
	"io"
)

func isHelpFlag(arg string) bool {
	return arg == "--help" || arg == "-h"
}

func wantsCommandHelp(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if isHelpFlag(arg) {
			return true
		}
	}
	return false
}

func commandHelp(w io.Writer, cmd string) error {
	text, ok := commandUsage[cmd]
	if !ok {
		return fmt.Errorf("unknown command %q", cmd)
	}
	fmt.Fprintf(w, "usage: msg %s\n", text)
	return nil
}

var commandUsage = map[string]string{
	"send": `send [--thread <id>] [--reply <id>] [--] "<text>" [to-jid]

Send a direct message (default recipient: XMPP_TO).
  --thread <id>  send in the given thread
  --reply <id>   quote and reply to the inbox message with this sid or id
  --             treat everything after -- as literal arguments (e.g. msg send -- --help)`,
	"room": `room [--thread <id>] [--reply <id>] [--] "<text>"

Send a groupchat message to XMPP_ROOM.
  --thread <id>  send in the given thread
  --reply <id>   quote and reply to the inbox message with this sid or id
  --             treat everything after -- as literal arguments (e.g. msg room -- --help)`,
	"typing": `typing [to-jid | --room]

Send a composing indicator to the given JID (default: XMPP_TO) or to XMPP_ROOM.`,
	"send-file": `send-file [--thread <id>] <path> [to-jid]

Upload a file and send the link (default recipient: XMPP_TO).
  --thread <id>  send in the given thread`,
	"room-file": `room-file [--thread <id>] <path>

Upload a file and post the link to XMPP_ROOM.
  --thread <id>  send in the given thread`,
	"react": `react <emoji> [to-jid | --room] [--id <id>]

React to a message in the direct chat (default: XMPP_TO) or in XMPP_ROOM.
  --id <id>  target this message (sid or id) instead of the latest one`,
	"disco": `disco [target]

List XMPP service discovery items for a domain (default: the domain of XMPP_TO).`,
	"register": `register <name> [password]

Provision a persona using the ejabberd HTTP Admin API and save its credentials.
Requires XMPP_API_URL, XMPP_API_USER and XMPP_API_PASSWORD in .env.
A password is generated if omitted.`,
	"check": `check [--follow | [--since <ts|date>] [--in <seconds>] [--no-receipt]]

Print unread inbox messages since the last check.
  --follow       stream new messages as JSON lines without changing the cursor or sending receipts
  --since        use an RFC3339 timestamp or YYYY-MM-DD date instead of the cursor
  --in           declare when the next check is expected, in seconds
  --no-receipt   skip sending read receipts for this check`,
	"listen": `listen [--background | -b] [--no-last-activity]

Run the daemon that logs incoming messages and joins XMPP_ROOM if configured.
  --background, -b    detach and log to listen.log
  --no-last-activity  omit idle presence and refuse last-activity queries`,
	"status": `status

Show whether the listen daemon is running, connected, or reconnecting.`,
	"stop": `stop

Stop the listen daemon.`,
}
