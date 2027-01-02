"""Local, opt-in, read-only LarkAgentX source for Alex. Python 3.11+."""

import argparse
import asyncio
from collections import deque
from contextlib import ExitStack, suppress
import json
import os
from pathlib import Path
import secrets
import signal
import socket
import sys

PROTOCOL = "alex.messages.v1"
# A device of before asks in these words and takes no App. Until all of them are newer
# than 3.0.3545 it gets the answer it knows, so either side can be updated first.
BEFORE = "alex.larkagentx.messages.v1"
APP = dict(ID="feishu", Name="飞书", Open="https://applink.feishu.cn/client/chat/open?openChatId={chat}",
           Marks=["to_me", "private"])
LEASE = 15
NAMES_MOST = 40
TEXT_MOST = 32000


def chatter(client, uid):
    response = client.api("chatters.PullChattersByIdsRequest", {"chatterIds": [uid]})
    return response["chatters"][uid]


def identity(client):
    uid = str(client.auth.fetch_web_user().get("id") or "")
    if not uid or uid != str(client.auth.user_id):
        raise ValueError("account mismatch")
    tenant = str(chatter(client, uid).get("tenantId") or "")
    if not tenant:
        raise ValueError("missing tenant")
    return uid, tenant


def escaped(text):
    return "".join("\\" + c if c in "\\*_`[]<#~|" else c for c in text)


def rich(tree):
    """Rich text as Markdown, with its lists, links, code and emphasis."""
    from larkx.proto import gateway, proto_pb2
    kinds = gateway._lark_all().entities.RichTextElement
    parts = (tree.get("elements") or {}).get("dictionary") or {}
    seen = set()

    def number(tag):
        return tag if isinstance(tag, int) else kinds.Tag.Value(tag)

    def leaf(tag, prop):
        if tag == 5:
            return "@" + escaped(proto_pb2.AtProperty.FromString(prop).content.lstrip("@") or "有人")
        if tag in (6, 17):
            link = kinds.AnchorProperty.FromString(prop)
            to = link.href or kinds.LinkProperty.FromString(prop).url
            words = escaped(link.content or link.textContent or to).replace("\n", " ")
            if to.startswith(("https://", "http://")):
                return f"[{words}]({to.replace('(', '%28').replace(')', '%29').replace(' ', '%20')})"
            return words
        if tag == 10:
            key = kinds.EmotionProperty.FromString(prop).key
            return "[" + (key.removeprefix("Lark_Emoji_").rsplit("_", 1)[0] if key.startswith("Lark_Emoji_") else key or "表情") + "]"
        if tag == 31:
            return fence(kinds.CodeBlockProperty.FromString(prop).content)
        if tag == 37:
            return fence("\n".join("".join(c.content for c in line.contents)
                                   for line in kinds.CodeBlockV2Property.FromString(prop).contents))
        if tag == 2:
            return "[图片]"
        if tag in (18, 4):
            return "[视频]"
        return escaped(proto_pb2.TextProperty.FromString(prop).content)

    def fence(code):
        return "\n```\n" + code.rstrip("\n").replace("```", "'''") + "\n```\n"

    def walk(key, depth=0, mark=""):
        node = parts.get(key)
        if key in seen or not isinstance(node, dict) or depth > 60:
            return ""
        seen.add(key)
        tag = number(node.get("tag", 1))
        below = node.get("childIds") or []
        if tag == 32:
            return "\n\n---\n\n"
        if tag in (26, 27):
            return "\n" + "".join(walk(k, depth + 1, f"{i}. " if tag == 27 else "- ") for i, k in enumerate(below, 1)) + "\n"
        try:
            words = "".join(walk(k, depth + 1) for k in below) if below else leaf(tag, node.get("property") or b"")
        except Exception:
            words = "[读不出的内容]"
        if tag == 28:
            return (mark or "- ") + words.strip("\n").replace("\n", "\n   ") + "\n"
        if tag == 29:
            return "\n\n> " + words.strip("\n").replace("\n", "\n> ") + "\n\n"
        if tag in (23, 24, 25, 44, 45, 46):
            return "\n\n**" + words.strip().replace("**", "") + "**\n\n"
        if tag == 40:
            return "\n" + words.strip(" ·")
        if tag == 41:
            return words.strip("\n").replace("\n", " ") + " · "
        style = node.get("style") or {}
        # Markdown takes emphasis only around words, never around a space.
        if words.strip() and words == words.strip() and "\n" not in words:
            if tag == 7 or style.get("fontWeight") == "bold":
                words = f"**{words}**"
            if tag == 8 or style.get("fontStyle") == "italic":
                words = f"*{words}*"
            if "lineThrough" in str(style.get("textDecoration", "")):
                words = f"~~{words}~~"
        return words + "\n" if tag == 3 else words

    roots = list(tree.get("elementIds") or [])
    roots += sorted((k for k in parts if k not in roots), key=lambda k: int(k) if str(k).isdigit() else 0)
    return "".join(walk(k) for k in roots).strip()


def keep_app(decoders, every):
    """The SDK leaves out which app sent a message in the name of a person, and whom
    it calls by name. Its short forms of a push and a card do not even know of that,
    so they are read once more."""
    plain, pushed = decoders.message_dict, decoders.push_messages

    def message_dict(raw, *args, **kwargs):
        msg = plain(raw, *args, **kwargs)
        app = (raw.get("authorizedSource") or {}).get("sourceId")
        # A card names the app that made it. Passed on by somebody, it was not sent by that app.
        if not app and msg.get("msg_type") == 14 and not (raw.get("originalSenderId") or raw.get("parentSourceMessageId")):
            with suppress(Exception):
                app = every.entities.CardContent.FromString(raw.get("content") or b"").appId
        msg["app"] = str(app or "")
        msg["called"] = {str(u) for u in raw.get("atUserIdList") or ()}
        return msg

    def push_messages(payload):
        found = pushed(payload)
        if found:
            with suppress(Exception):  # The message counts for more than what is said about it.
                full = {m.id: m for m in every.messages.PushMessagesRequest.FromString(payload).messages.values()}
                for msg in found:
                    if m := full.get(str(msg["msg_id"])):
                        msg["app"] = str(m.authorizedSource.sourceId or msg["app"])
                        msg["called"] |= {str(u) for u in m.atUserIdList}
        return found

    decoders.message_dict, decoders.push_messages = message_dict, push_messages


def kind_of(who):
    """A person, a bot, or a bot that Feishu calls a digital employee."""
    kind = who.get("type")
    if kind in (3, "AI") or kind in (2, "BOT") and (who.get("botConfig") or {}).get("isAgent"):
        return "agent"
    return "bot" if kind in (2, "BOT") else "user" if kind in (1, "USER") else "other"


def calls(msg, owner):
    """Whether it calls the owner by name. Calling everybody is not that."""
    called = msg.get("called")
    if called:
        return owner in called
    text = str(msg.get("content") or "")
    return bool(msg.get("at_me")) and "@所有人" not in text and "@all" not in text.lower()


def readable(msg):
    """The words of a message, with what the SDK leaves out of its summary."""
    text, data, kind = msg.get("content") or "", msg.get("content_data"), msg.get("msg_type")
    if isinstance(data, dict) and kind in (2, 14):
        try:
            if kind == 2:
                body = rich(data.get("richText") or {}) or escaped(data.get("text") or "")
                text = "\n\n".join(p for p in ("[富文本] " + (f"**{escaped(data['title'])}**" if data.get("title") else ""), body) if p.strip())
            else:
                head = data.get("cardHeader") or {}
                title = head.get("title") or head.get("mainTitle") or ""
                # Alex reads the card. The summary of the SDK stops in the middle of it.
                body = data.get("jsonCard") or escaped(data.get("cardDesc") or "") or rich(data.get("richtext") or {})
                text = " ".join(p for p in ("[卡片]", title, body) if p)
        except Exception:
            text = msg.get("content") or ""
    # One long message must not count as a missed one.
    return text.encode()[:TEXT_MOST].decode(errors="ignore")


class Feed:
    """One verified account, one in-memory stream. Only the server loop writes it."""

    def __init__(self, client, owner, tenant, config):
        self.client = client
        self.owner = owner
        self.chats = config.get("Chats", [])
        self.exclude = config.get("Exclude", [])
        for items in (self.chats, self.exclude):
            if not isinstance(items, list) or any(not isinstance(v, str) or not v for v in items):
                raise ValueError("invalid chat filter")
        self.manifest = dict(Name=config["Name"], Account=owner, Tenant=tenant,
                             Chats=self.chats, Exclude=self.exclude)
        self.serial = asyncio.Lock()
        self.naming = asyncio.Lock()
        self.task = None
        self.lease = None
        self.epoch = None
        self.items = deque(maxlen=512)
        self.types = {}

    def expire(self):
        if self.lease:
            self.lease.cancel()
        if self.task:
            self.task.cancel()
        self.epoch = None
        self.pending = None
        self.items.clear()

    def enqueue(self, epoch, msg):
        if epoch != self.epoch or not epoch:
            return
        chat = str(msg.get("chat_id") or "")
        if not chat or len(chat) > 128:
            self.gap = True
            return
        if chat in self.exclude or (self.chats and chat not in self.chats):
            return
        try:
            self.pending.put_nowait(msg)
        except asyncio.QueueFull:
            self.gap = True

    async def normalize(self, epoch):
        while epoch == self.epoch:
            msg = await self.pending.get()
            try:
                sender = str(msg.get("from_id") or "")
                mid = str(msg.get("msg_id") or "")
                at = int(msg["create_time"]) * 1000
                text = readable(msg)
                if (not sender or not mid or len(sender) > 128 or len(mid) > 128
                        or not 0 < at < 2**63):
                    raise ValueError("invalid message")
                role = "self" if sender == self.owner else self.types.get(sender)
                if not role:
                    try:
                        profile = await asyncio.to_thread(chatter, self.client, sender)
                        kind = profile.get("type")
                        role = "user" if not isinstance(kind, bool) and kind in (1, "USER") else "unknown"
                        if len(self.types) < 4096 and role == "user":
                            self.types[sender] = role
                    except Exception:
                        role = "unknown"
                if epoch != self.epoch:
                    return
                app = str(msg.get("app") or "")  # A bot is an app itself.
                thread = msg.get("anchor") if msg.get("scope") == "topic" else ""
                self.items.append(dict(ID=mid, Chat=str(msg["chat_id"]), Sender=sender,
                                       SenderType=role, At=at, Text=text,
                                       Thread=str(thread or ""), Parent=str(msg.get("parent_id") or ""),
                                       App=app if role in ("self", "user") and app.isdecimal() and int(app) else "",
                                       ToMe=role != "self" and calls(msg, self.owner), Private=msg.get("chat_type") == 1))
                self.head += 1
            except (TypeError, KeyError, AttributeError, ValueError, OverflowError):
                self.gap = True

    async def listen(self, ready):
        loop = asyncio.get_running_loop()
        epoch = self.epoch

        # LarkClient dispatches on a private loop in another thread.
        async def message(msg):
            loop.call_soon_threadsafe(self.enqueue, epoch, msg)

        worker = asyncio.create_task(self.normalize(epoch))
        try:
            await self.client.connect_websocket(message, on_connected=ready.set)
        except Exception:
            pass  # Never expose upstream exception text, URLs or account data.
        finally:
            worker.cancel()
            with suppress(asyncio.CancelledError):
                await worker
            ready.set()

    async def events(self, cursor):
        async with self.serial:
            if cursor:
                epoch, seq = cursor.split(".")
                if not epoch or not seq.isdecimal() or len(seq) > 20:
                    raise ValueError("invalid cursor")
            if not cursor or not self.epoch or self.task.done():
                self.expire()
                if self.task:
                    with suppress(asyncio.CancelledError):
                        await self.task
                self.epoch = secrets.token_hex(16)
                self.head = 0
                self.gap = False
                self.bad_frames = getattr(self.client, "_bad_frames", 0)
                self.pending = asyncio.Queue(maxsize=512)
                ready = asyncio.Event()
                self.task = asyncio.create_task(self.listen(ready))
                try:
                    await asyncio.wait_for(ready.wait(), 10)
                    if self.task.done():
                        raise ConnectionError()
                except BaseException:
                    self.expire()
                    raise
            if self.lease:
                self.lease.cancel()
            self.lease = asyncio.get_running_loop().call_later(LEASE, self.expire)
            if not cursor:
                # A callback can arrive during the handshake. Deliver it on the
                # first committed read, never in the grant transaction itself.
                return dict(Epoch=self.epoch, Start=0, Head=0, Items=[], Gap=False)
            oldest = self.head - len(self.items)
            start = int(seq) if epoch == self.epoch else 0
            if not 0 <= start <= self.head:
                raise ValueError("invalid cursor")
            start = max(start, oldest)
            batch = []
            size = 0
            for item in list(self.items)[start - oldest:][:32]:
                size += len(json.dumps(item, ensure_ascii=False).encode())
                if size > 512 * 1024:
                    break
                batch.append(item)
            if getattr(self.client, "_bad_frames", 0) != self.bad_frames:
                self.gap = True
            return dict(Epoch=self.epoch, Start=start, Head=self.head, Items=batch, Gap=self.gap)

    def names(self, chats, people, apps=()):
        """What Feishu shows for these conversations, people and apps. Only looked up, nothing is marked read."""
        chats = [c for c in chats if c not in self.exclude and (not self.chats or c in self.chats)]
        found, peers = {}, {}
        if chats:
            got = self.client.api("chats.PullChatsByIdsRequest", {"chatIds": chats}) or {}
            got = {str(k): v for k, v in (got.get("chats") or {}).items()}
            try:
                opened = self.client.translate_open_chat_ids(chats)
            except Exception:
                opened = {}
            for cid in chats:
                chat = got.get(cid) or {}
                direct = chat.get("type") in (1, "P2P")
                if direct:  # It has no name of its own, only the two who are in it.
                    pair = [u for u in str(chat.get("key") or "").split(":") if u]
                    peers[cid] = next((u for u in pair if u != self.owner), self.owner if pair else "")
                found[cid] = dict(Name=str(chat.get("name") or "")[:200], Open=str(opened.get(cid) or ""), Direct=direct)
        called, kinds, mail = {}, {}, {}
        wanted = list(dict.fromkeys(u for u in (*people, *peers.values()) if u))
        if wanted:
            got = self.client.api("chatters.PullChattersByIdsRequest", {"chatterIds": wanted}) or {}
            for uid, who in (got.get("chatters") or {}).items():
                called[str(uid)] = str(who.get("alias") or who.get("name") or "")[:200]
                kinds[str(uid)] = kind_of(who)
                mail[str(uid)] = str(who.get("email") or who.get("enterpriseEmail") or "").partition("@")[0][:64]
        for cid, uid in peers.items():
            found[cid]["Name"] = called.get(uid, "")
        sent = {}
        if apps:
            with suppress(Exception):  # The rest is worth telling without them.
                got = self.client.api("open_app_info.PullAppInfoRequest", {"appIds": [int(a) for a in apps]}) or {}
                sent = {str(a): str(app.get("name") or "")[:200] for a, app in (got.get("appInfo") or {}).items()}
        return dict(Chats=found, People={u: called[u] for u in people if called.get(u)},
                    Kinds={u: kinds[u] for u in people if u in kinds},
                    Mail={u: mail[u] for u in people if mail.get(u) and kinds.get(u) == "user"},
                    Apps={a: sent[a] for a in apps if sent.get(a)})

    async def handle(self, reader, writer):
        async def send(obj):
            writer.write(json.dumps(obj, ensure_ascii=False).encode() + b"\n")
            await writer.drain()

        try:
            async with asyncio.timeout(14):
                hello = json.loads(await reader.readline())
                if hello == {"Op": "manifest", "Protocol": PROTOCOL}:
                    await send(dict(self.manifest, Protocol=PROTOCOL, App=APP))
                elif hello == {"Op": "manifest", "Protocol": BEFORE}:
                    await send(dict(self.manifest, Protocol=BEFORE))
                else:
                    return
                line = await reader.readline()
                if not line:  # Preview never subscribes.
                    return
                req = json.loads(line)
                if (isinstance(req, dict) and set(req) == {"Op", "Cursor"}
                        and req["Op"] == "events_next" and isinstance(req["Cursor"], str)):
                    await send(await self.events(req["Cursor"]))
                elif isinstance(req, dict) and set(req) | {"Apps"} == {"Op", "Chats", "People", "Apps"} and req["Op"] == "names":
                    chats, people, apps = req["Chats"], req["People"], req.get("Apps", [])
                    if (any(not isinstance(v, list) for v in (chats, people, apps)) or not 0 < len(chats) + len(people) + len(apps) <= NAMES_MOST
                            or any(not isinstance(v, str) or not v for v in (*chats, *people, *apps)) or any(not a.isdecimal() for a in apps)):
                        return
                    async with self.naming:
                        try:
                            named = await asyncio.to_thread(self.names, chats, people, apps)
                        except Exception:
                            return  # Never expose upstream exception text, URLs or account data.
                    await send(named)
        except (ValueError, OSError, TimeoutError):
            pass
        finally:
            writer.close()


async def serve(path, feed):
    stop = asyncio.Event()
    for sig in (signal.SIGINT, signal.SIGTERM):
        asyncio.get_running_loop().add_signal_handler(sig, stop.set)
    # Bind directly. asyncio's path= convenience can unlink a live listener.
    with socket.socket(socket.AF_UNIX) as endpoint:
        endpoint.bind(str(path))
        inode = path.stat()
        try:
            path.chmod(0o600)
            async with await asyncio.start_unix_server(feed.handle, sock=endpoint, limit=4096) as server:
                await server.start_serving()
                await stop.wait()
        finally:
            feed.expire()
            if path.exists() and os.path.samestat(path.lstat(), inode):
                path.unlink()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--node-dir", type=Path, required=True)
    parser.add_argument("--name", required=True)
    parser.add_argument("--account", required=True, help="Existing authorized LarkAgentX account alias")
    args = parser.parse_args()
    directory = args.node_dir
    if directory.stat().st_mode & 0o077 or directory.stat().st_uid != os.getuid():
        raise ValueError("private Node directory required")
    entries = json.loads((directory / "feishu-sources.json").read_text())
    config, = [entry for entry in entries if entry["Name"] == args.name]
    name = config["Socket"]
    if config["Provider"] != "larkagentx" or Path(name).name != name or not name.endswith(".sock"):
        raise ValueError("invalid source")

    os.umask(0o077)
    os.environ["LARKX_NO_DOTENV"] = "1"
    from loguru import logger
    logger.remove()
    import larkx
    from larkx.listener import AccountLock, UserLock
    if larkx.__version__ != "2.1.0":
        raise ValueError("unsupported version")
    from larkx.proto import decoders, gateway
    keep_app(decoders, gateway._lark_all())

    with ExitStack() as stack:
        def lock(guard):
            if not guard.acquire():
                raise ValueError("account busy")
            stack.callback(guard.release)

        lock(AccountLock(args.account))
        auth = larkx.LarkAuth(args.account)
        if not (auth.user_id and auth.app_key and auth.cookies):
            raise ValueError("existing verified account required")
        client = larkx.LarkClient(auth)
        stack.callback(client.close)
        uid, tenant = identity(client)
        lock(UserLock(auth.region.name, uid))
        asyncio.run(serve(directory / name, Feed(client, uid, tenant, config)))


if __name__ == "__main__":
    try:
        main()
    except Exception:
        sys.exit("Source unavailable. Check private directory, socket, SDK version and account authorization.")
