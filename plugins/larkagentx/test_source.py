"""Offline fixture for the protocol and the owner browser. Never loads an account."""
import asyncio
import json
from pathlib import Path
import sys
import time
import unittest
from types import SimpleNamespace

from source import Feed, identity, serve


class FakeClient:
    auth = SimpleNamespace(user_id="me", fetch_web_user=lambda: {"id": "me"})
    calls = 0

    def api(self, method, args):
        if method == "chats.PullChatsByIdsRequest":
            known = {"room": {"type": 2, "name": "彩排群"}, "pair": {"type": 1, "key": "user:me"}}
            return {"chats": {c: known[c] for c in args["chatIds"] if c in known}}
        assert method == "chatters.PullChattersByIdsRequest"
        if args["chatterIds"] == ["missing"]:
            raise ConnectionError()
        called = {"me": {"name": "本人"}, "user": {"name": "周一", "alias": "小周"}, "bot": {"name": "值班助手"}}
        return {"chatters": {uid: {"tenantId": "tenant", "type": 2 if uid == "bot" else 1, **called.get(uid, {})}
                             for uid in args["chatterIds"] if uid != "missing"}}

    def translate_open_chat_ids(self, chats):
        return {c: "oc_" + c for c in chats}

    async def connect_websocket(self, callback, on_connected):
        self.calls += 1
        self.disconnect = asyncio.Event()
        on_connected()
        # On connecting, Feishu first hands over what this device has not had yet.
        for sender in ("old", "me", "bot", "missing", "user", "user", "excluded"):
            msg = dict(msg_id=sender, chat_id="other" if sender == "excluded" else "room",
                       from_id=sender, create_time=int(time.time()) - 7 * 86400 * (sender == "old"), content="fixture-" + sender,
                       scope="topic", anchor="topic1", parent_id="parent1")
            await asyncio.to_thread(asyncio.run, callback(msg))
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
        self.assertEqual(client.calls, 0)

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
        config, = json.loads((directory / "feishu-sources.json").read_text())
        client = FakeClient()
        asyncio.run(serve(directory / config["Socket"], Feed(client, *identity(client), config)))
    else:
        unittest.main()
