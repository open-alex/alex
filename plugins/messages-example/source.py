"""The smallest source of messages for Alex: what stands in a file, line by line. Python 3.11+.

Start here to connect an app of your own. docs/message-sources.md explains each answer.
A line is {"ID", "Chat", "Sender", "Text"} and, where it is so, "SenderType", "ToMe",
"Private", "Thread" and "Parent". Nothing here reads an account or the network.
"""

import argparse
import asyncio
import json
import os
from pathlib import Path
import secrets
import time

PROTOCOL = "alex.messages.v1"
MOST = 32  # messages in one answer


class Source:
    def __init__(self, config, app, lines, names):
        self.config, self.app, self.lines, self.names = config, app, lines, names
        self.epoch, self.items, self.taken = secrets.token_hex(16), [], len(self.written())

    def written(self):
        return self.lines.read_text().splitlines() if self.lines.exists() else []

    def manifest(self):
        """Who it reads for, and what it is limited to. Alex compares both with its own list."""
        return dict(Protocol=PROTOCOL, App=self.app, Name=self.config["Name"], Tenant="example", Account="me",
                    Chats=self.config.get("Chats", []), Exclude=self.config.get("Exclude", []))

    def read(self):
        """Takes in the lines that were added, but never a conversation that was not agreed to."""
        chats, exclude = self.config.get("Chats", []), self.config.get("Exclude", [])
        new = self.written()[self.taken:]
        self.taken += len(new)
        for it in map(json.loads, new):
            if it["Chat"] in exclude or chats and it["Chat"] not in chats:
                continue
            self.items.append(dict(dict(SenderType="user", At=int(time.time() * 1000), Thread="", Parent="", App="",
                                        ToMe=False, Private=False), **it))

    def events(self, cursor):
        """What came since. The cursor is the run of this program and how many were read in it."""
        if not cursor:  # He has just agreed. What came before that is not handed over.
            self.items, self.taken = [], len(self.written())
            return dict(Epoch=self.epoch, Start=0, Head=0, Items=[], Gap=False)
        self.read()
        epoch, _, seq = cursor.partition(".")
        # Another run: it starts anew, and says that something may be missing in between.
        start = min(int(seq), len(self.items)) if epoch == self.epoch else 0
        return dict(Epoch=self.epoch, Start=start, Head=len(self.items), Items=self.items[start:start + MOST], Gap=False)

    def named(self, asked):
        """Names for what it was asked about, and nothing else."""
        chats, people = self.names.get("Chats", {}), self.names.get("People", {})
        return dict(Chats={c: dict(Name=chats[c], Open=c, Direct=c.startswith("dm")) for c in asked["Chats"] if c in chats},
                    People={p: people[p] for p in asked["People"] if p in people},
                    Kinds={p: "user" for p in asked["People"] if p in people}, Mail={}, Apps={})

    async def handle(self, reader, writer):
        async def send(answer):
            writer.write(json.dumps(answer, ensure_ascii=False).encode() + b"\n")
            await writer.drain()

        try:
            async with asyncio.timeout(10):
                if json.loads(await reader.readline()) != {"Op": "manifest", "Protocol": PROTOCOL}:
                    return
                await send(self.manifest())
                line = await reader.readline()
                if not line:  # only a look, before he agreed
                    return
                asked = json.loads(line)
                if asked["Op"] == "events_next":
                    await send(self.events(asked["Cursor"]))
                elif asked["Op"] == "names":
                    await send(self.named(asked))
        except (ValueError, KeyError, OSError, TimeoutError):
            pass
        finally:
            writer.close()


async def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--node-dir", type=Path, required=True)
    parser.add_argument("--name", required=True)
    args = parser.parse_args()
    config, = [it for it in json.loads((args.node_dir / "feishu-sources.json").read_text()) if it["Name"] == args.name]
    example = json.loads((args.node_dir / (args.name + ".example.json")).read_text())
    path = args.node_dir / config["Socket"]
    os.umask(0o077)
    source = Source(config, example["App"], args.node_dir / (args.name + ".jsonl"), example)
    try:
        async with await asyncio.start_unix_server(source.handle, path) as server:
            path.chmod(0o600)
            await server.serve_forever()
    finally:
        path.unlink(missing_ok=True)


if __name__ == "__main__":
    asyncio.run(main())
