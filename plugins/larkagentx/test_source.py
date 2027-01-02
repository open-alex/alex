"""Offline fixture for the protocol and the owner browser. Never loads an account."""
import asyncio
import json
from pathlib import Path
import sys
import time
import unittest
from types import SimpleNamespace

from source import Feed, calls, identity, keep_app, readable, serve


class FakeClient:
    auth = SimpleNamespace(user_id="me", fetch_web_user=lambda: {"id": "me"})
    calls = 0
    script = None  # a file with one message a line, said as the browser test adds them

    def api(self, method, args):
        if method == "chats.PullChatsByIdsRequest":
            known = {"room": {"type": 2, "name": "彩排群"}, "pair": {"type": 1, "key": "user:me"}}
            return {"chats": {c: known[c] for c in args["chatIds"] if c in known}}
        assert method in ("chatters.PullChattersByIdsRequest", "open_app_info.PullAppInfoRequest")
        if args.get("chatterIds") == ["missing"]:
            raise ConnectionError()
        if method == "open_app_info.PullAppInfoRequest":
            return {"appInfo": {a: {"name": "日报助手"} for a in args["appIds"] if a == 77}}
        called = {"me": {"name": "本人", "email": "benren@example.com"}, "user": {"name": "周一", "alias": "小周", "enterpriseEmail": "zhouyi.x@example.com"},
                  "bot": {"name": "值班助手"}, "worker": {"name": "小数", "type": 2, "botConfig": {"isAgent": True}}}
        return {"chatters": {uid: {"tenantId": "tenant", "type": 2 if uid == "bot" else 1, **called.get(uid, {})}
                             for uid in args["chatterIds"] if uid != "missing"}}

    def translate_open_chat_ids(self, chats):
        return {c: "oc_" + c for c in chats}

    async def connect_websocket(self, callback, on_connected):
        self.calls += 1
        self.disconnect = asyncio.Event()
        on_connected()
        # On connecting, Feishu first hands over what this device has not had yet.
        # With a script that is there already, nothing is said but what it says.
        for sender in () if self.script and self.script.exists() else ("old", "me", "bot", "missing", "user", "user", "excluded"):
            msg = dict(msg_id=sender, chat_id="other" if sender == "excluded" else "room",
                       from_id=sender, create_time=int(time.time()) - 7 * 86400 * (sender == "old"), content="fixture-" + sender,
                       scope="topic", anchor="topic1", parent_id="parent1", at_me=sender == "user", chat_type=2, app="77" if sender in ("user", "bot") else "")
            if sender == "bot":
                card = json.dumps({"header": {"title": {"tag": "plain_text", "content": "彩排提醒"}}, "elements": [
                    {"tag": "markdown", "content": "**还差 2 项**，见 [清单](https://example.com/list)"},
                    *({"tag": "div", "text": {"tag": "lark_md", "content": f"第 {n} 项已过"}} for n in range(40)),
                    {"tag": "action", "actions": [{"tag": "button", "text": {"tag": "plain_text", "content": "我知道了"}}]},
                ]}, ensure_ascii=False)
                msg.update(msg_type=14, content="[卡片] 彩排提醒 " + card[:2000],
                           content_data={"cardHeader": {"title": "彩排提醒"}, "jsonCard": card})
            await asyncio.to_thread(asyncio.run, callback(msg))
        told = 0
        while self.script and not self.disconnect.is_set():
            lines = self.script.read_text().splitlines() if self.script.exists() else []
            for line in lines[told:]:
                more = json.loads(line)
                await asyncio.to_thread(asyncio.run, callback(dict(create_time=int(time.time()), chat_type=1 if more["chat_id"] == "pair" else 2, **more)))
            told = len(lines)
            await asyncio.sleep(0.2)
        await self.disconnect.wait()


class SourceTest(unittest.IsolatedAsyncioTestCase):
    async def test_read_only(self):
        client = FakeClient()
        feed = Feed(client, *identity(client), {"Name": "test", "Exclude": ["other"]})
        self.addCleanup(feed.expire)
        self.assertEqual(feed.manifest["Tenant"], "tenant")
        self.assertEqual(client.calls, 0)
        head = await feed.events("")
        self.assertEqual(head["Items"], [])
        cursor = head["Epoch"] + ".0"
        async with asyncio.timeout(3):
            while feed.head < 6:
                await asyncio.sleep(0.005)
        batch = await feed.events(cursor)
        self.assertEqual(batch, await feed.events(cursor))
        items = batch["Items"]
        self.assertEqual([m["SenderType"] for m in items], ["user", "self", "unknown", "unknown", "user", "user"])
        self.assertEqual(items[-1]["Thread"], "topic1")
        self.assertEqual(items[-1]["Parent"], "parent1")
        self.assertEqual([m["ToMe"] for m in items], [False, False, False, False, True, True])
        self.assertEqual([m["Private"] for m in items], [False] * 6)
        self.assertEqual([m["App"] for m in items], ["", "", "", "", "77", "77"])
        self.assertEqual(batch["Head"], 6)
        old = feed.epoch
        client.disconnect.set()
        await feed.task
        self.assertNotEqual((await feed.events(cursor))["Epoch"], old)
        feed.expire()
        feed.enqueue(old, {})
        self.assertFalse(feed.items)
        self.assertIsNone(feed.epoch)

    async def test_expiry_and_overflow(self):
        from unittest.mock import patch
        client = FakeClient()
        feed = Feed(client, *identity(client), {"Name": "test", "Chats": ["room"]})
        self.addCleanup(feed.expire)
        with patch("source.LEASE", 0.1):
            head = await feed.events("")
            for _ in range(513):
                feed.enqueue(head["Epoch"], {"chat_id": "room"})
            self.assertTrue(feed.gap)
            async with asyncio.timeout(3):
                await asyncio.gather(feed.task, return_exceptions=True)
            self.assertIsNone(feed.pending)
            self.assertFalse(feed.items)

    async def test_both_sides_of_an_update(self):
        """A device of before and one of now each get what they know."""
        from source import BEFORE, PROTOCOL
        client = FakeClient()
        feed = Feed(client, *identity(client), {"Name": "test"})
        self.addCleanup(feed.expire)

        async def ask(protocol):
            reader, sent = asyncio.StreamReader(), []
            reader.feed_data(json.dumps({"Op": "manifest", "Protocol": protocol}).encode() + b"\n")
            reader.feed_eof()

            async def drain():
                pass
            await feed.handle(reader, SimpleNamespace(write=sent.append, drain=drain, close=lambda: None))
            return [json.loads(it) for it in sent]

        old, = await ask(BEFORE)
        self.assertEqual(set(old), {"Protocol", "Name", "Tenant", "Account", "Chats", "Exclude"})
        self.assertEqual(old["Protocol"], BEFORE)
        new, = await ask(PROTOCOL)
        self.assertEqual((new["Protocol"], new["App"]["ID"]), (PROTOCOL, "feishu"))
        self.assertEqual(await ask("other"), [])
        self.assertEqual(client.calls, 0)

    def test_names(self):
        client = FakeClient()
        feed = Feed(client, *identity(client), {"Name": "test", "Exclude": ["other"]})
        got = feed.names(["room", "pair", "other", "gone"], ["user", "missing"])
        self.assertEqual(got["Chats"], {
            "room": dict(Name="彩排群", Open="oc_room", Direct=False),
            "pair": dict(Name="小周", Open="oc_pair", Direct=True),
            "gone": dict(Name="", Open="oc_gone", Direct=False),
        })
        self.assertEqual(got["People"], {"user": "小周"})
        self.assertEqual((got["Kinds"], got["Mail"], got["Apps"]), ({"user": "user"}, {"user": "zhouyi.x"}, {}))
        got = feed.names([], ["bot", "worker", "me"], ["77", "78"])
        self.assertEqual(got["Kinds"], {"bot": "bot", "worker": "agent", "me": "user"})
        self.assertEqual((got["Mail"], got["Apps"]), ({"me": "benren"}, {"77": "日报助手"}))
        self.assertEqual(client.calls, 0)

    def test_long_text_is_cut_and_not_a_gap(self):
        text = readable({"content": "长" * 20000})
        self.assertLessEqual(len(text.encode()), 32000)
        self.assertEqual(set(text), {"长"})
        # Nothing known about it is worse than what the SDK made of it.
        self.assertEqual(readable({"msg_type": 2, "content": "原样", "content_data": {"richText": 3}}), "原样")

    def test_rich_text(self):
        try:
            from larkx.proto import gateway, proto_pb2
            from larkx.proto.decoders import message_dict
        except ModuleNotFoundError as exc:
            if exc.name != "larkx":
                raise
            self.skipTest("optional isolated SDK")
        kinds = gateway._lark_all().entities.RichTextElement
        post = proto_pb2.PostContent(title="周会")
        words = lambda text: proto_pb2.TextProperty(content=text).SerializeToString()
        link = kinds.AnchorProperty(href="https://example.com/a(1)", content="纪要").SerializeToString()
        bad = kinds.AnchorProperty(href="file:///etc/passwd", content="本地").SerializeToString()
        for key, tag, prop, below, style in (
            ("1", 3, b"", ["2", "3", "4"], {}), ("2", 1, words("结论"), [], {"fontWeight": "bold"}),
            ("3", 1, words(" *通过* "), [], {}), ("4", 6, link, [], {}),
            ("5", 27, b"", ["6", "8"], {}), ("6", 28, b"", ["7"], {}), ("7", 1, words("一"), [], {}),
            ("8", 28, b"", ["9"], {}), ("9", 6, bad, [], {}),
        ):
            node = post.richText.elements.dictionary[key]
            node.tag, node.property = tag, prop
            node.childIds.extend(below)
            node.style.update(style)
        post.richText.elementIds.extend(["1", "5"])
        msg = message_dict(dict(id="4", fromId="3", chatId="2", chatType=2, type=2, createTime=1, content=post.SerializeToString()))
        self.assertEqual(readable(msg), "[富文本] **周会**\n\n**结论** \\*通过\\* [纪要](https://example.com/a%281%29)\n\n1. 一\n2. 本地")

    def test_sent_from_an_app(self):
        try:
            from larkx.proto import decoders, gateway
        except ModuleNotFoundError as exc:
            if exc.name != "larkx":
                raise
            self.skipTest("optional isolated SDK")
        plain = decoders.message_dict, decoders.push_messages
        self.addCleanup(lambda: [setattr(decoders, n, f) for n, f in zip(("message_dict", "push_messages"), plain)])
        every = gateway._lark_all()
        keep_app(decoders, every)
        push = every.messages.PushMessagesRequest()
        card = every.entities.CardContent(appId=77, jsonCard="{}").SerializeToString()
        for mid, kind, content, more in (("1", 4, b"", {}), ("2", 14, card, {}), ("3", 14, card, {"originalSenderId": "9"}), ("4", 4, b"", {"via": 78})):
            m = push.messages[mid]
            m.id, m.type, m.fromId, m.chatId, m.content = mid, kind, "user", "room", content
            m.originalSenderId = more.get("originalSenderId", "")
            if more.get("via"):
                m.authorizedSource.sourceId = more["via"]
        got = {m["msg_id"]: m["app"] for m in decoders.push_messages(push.SerializeToString())}
        self.assertEqual(got, {"1": "", "2": "77", "3": "", "4": "78"})

    def test_called_by_name(self):
        for want, msg in ((True, {"called": {"me", "x"}}), (False, {"called": {"x"}, "at_me": True}), (True, {"at_me": True, "content": "@本人 在吗"}),
                          (False, {"at_me": True, "content": "@所有人 开会"}), (False, {})):
            self.assertEqual(calls(msg, "me"), want, msg)
        try:
            from larkx.proto import decoders, gateway
        except ModuleNotFoundError as exc:
            if exc.name != "larkx":
                raise
            self.skipTest("optional isolated SDK")
        plain = decoders.message_dict, decoders.push_messages
        self.addCleanup(lambda: [setattr(decoders, n, f) for n, f in zip(("message_dict", "push_messages"), plain)])
        keep_app(decoders, gateway._lark_all())
        push = gateway._lark_all().messages.PushMessagesRequest()
        m = push.messages["1"]
        m.id, m.type, m.fromId, m.chatId, m.chatType = "1", 4, "user", "room", 2
        m.atUserIdList.append(42)
        msg, = decoders.push_messages(push.SerializeToString())
        self.assertTrue(calls(msg, "42"))
        self.assertFalse(calls(msg, "43"))

    def test_wrong_identity(self):
        client = FakeClient()
        client.auth = SimpleNamespace(user_id="other", fetch_web_user=lambda: {"id": "me"})
        with self.assertRaises(ValueError):
            identity(client)

    def test_sdk_shape(self):
        try:
            from larkx.proto.decoders import message_dict
            from larkx import LarkClient
            from larkx.listener import AccountLock, UserLock
        except ModuleNotFoundError as exc:
            if exc.name != "larkx":
                raise
            self.skipTest("optional isolated SDK")
        self.assertTrue(all(hasattr(lock, "release") for lock in (UserLock, AccountLock)))
        self.assertTrue(asyncio.iscoroutinefunction(LarkClient.connect_websocket))
        decoded = message_dict(dict(id="4", fromId="3", chatId="2", rootId="1", chatType=2,
                                    type=4, createTime=1800000000))
        self.assertEqual((decoded["msg_id"], decoded["from_id"], decoded["chat_id"],
                          decoded["scope"], decoded["anchor"], decoded["create_time"]),
                         ("4", "3", "2", "topic", "1", 1800000000))


if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "--fixture":
        directory = Path(sys.argv[2])
        config, = [it for it in json.loads((directory / "feishu-sources.json").read_text()) if it["Provider"] == "larkagentx"]
        client = FakeClient()
        client.script = directory / "lark-says.jsonl"
        asyncio.run(serve(directory / config["Socket"], Feed(client, *identity(client), config)))
    else:
        unittest.main()
