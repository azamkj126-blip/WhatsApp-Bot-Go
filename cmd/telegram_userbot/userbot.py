#!/usr/bin/env python3
"""Fast concurrent Telegram Userbot runner backed by the Go BAYMAX HTTP bridge (zero emojis)."""

import asyncio
import base64
import io
import json
import os
import urllib.request
from typing import Set

from telethon import TelegramClient, events, functions

API_ID = int(os.environ.get("TG_API_ID", "0"))
API_HASH = os.environ.get("TG_API_HASH", "")
SESSION_PATH = os.environ.get("TG_SESSION_PATH", "/home/lennox/tdata_session")
BRIDGE_URL = os.environ.get("TELEGRAM_BRIDGE_URL", "http://127.0.0.1:8787/api/dispatch")
INLINE_BOT_USERNAME = os.environ.get("TELEGRAM_BOT_USERNAME", "").strip().lstrip("@")

bot_sent_ids: Set[int] = set()
pending_chats: Set[int] = set()

INLINE_MENU_PREFIXES = (
    ".اوامر", ".أوامر", "/start", "/menu", "/help",
    ".بينتريست", ".بحث", "/pin",
    ".قران", ".قرآن", "/quran",
    ".اكيناتور", ".أكيناتور", ".مارد", "/akinator",
    ".شطرنج", "/chess", ".اكس", "/xo",
)


def record_sent(msg):
    if msg is not None and getattr(msg, "id", None):
        bot_sent_ids.add(msg.id)
        if len(bot_sent_ids) > 1500:
            bot_sent_ids.clear()


def call_bridge(payload: dict) -> dict:
    data = json.dumps(payload).encode("utf-8")
    req = urllib.request.Request(
        BRIDGE_URL,
        data=data,
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=180) as resp:
        return json.loads(resp.read().decode("utf-8"))


async def handle_group_admin(client: TelegramClient, event, text: str) -> bool:
    if not event.is_group:
        return False
    low = text.strip().lower()
    parts = text.strip().split()
    cmd = parts[0].lower()

    if cmd == ".حذف":
        count = 1
        if len(parts) > 1 and parts[1].isdigit():
            count = min(int(parts[1]), 50)
        if event.is_reply and len(parts) == 1:
            replied = await event.get_reply_message()
            if replied:
                await client.delete_messages(event.chat_id, [replied.id, event.id])
                return True
        msgs = await client.get_messages(event.chat_id, limit=count + 1)
        await client.delete_messages(event.chat_id, [m.id for m in msgs])
        return True

    if cmd == ".طرد" and event.is_reply:
        replied = await event.get_reply_message()
        if replied and replied.sender_id:
            await client.kick_participant(event.chat_id, replied.sender_id)
            record_sent(await event.reply("تم طرد العضو."))
            return True

    if cmd == ".ميوت" and event.is_reply:
        replied = await event.get_reply_message()
        if replied and replied.sender_id:
            await client.edit_permissions(event.chat_id, replied.sender_id, send_messages=False)
            record_sent(await event.reply("تم كتم العضو."))
            return True

    if low.startswith(".فك ميوت") and event.is_reply:
        replied = await event.get_reply_message()
        if replied and replied.sender_id:
            await client.edit_permissions(event.chat_id, replied.sender_id, send_messages=True)
            record_sent(await event.reply("تم فك الكتم عن العضو."))
            return True

    if cmd == ".لينك":
        res = await client(functions.messages.ExportChatInviteRequest(peer=event.chat_id))
        record_sent(await event.reply(res.link))
        return True

    if low.startswith(".قفل") or low.startswith(".فتح"):
        allow = low.startswith(".فتح")
        await client.edit_permissions(event.chat_id, send_messages=allow)
        record_sent(await event.reply("تم فتح القروب." if allow else "تم قفل القروب."))
        return True

    if low.startswith(".منشن الكل"):
        note = text[len(".منشن الكل"):].strip()
        participants = await client.get_participants(event.chat_id, limit=100)
        mentions = []
        for p in participants:
            if not p.bot:
                name = (p.first_name or "عضو").replace("[", "").replace("]", "")
                mentions.append(f"[{name}](tg://user?id={p.id})")
        header = f"[ تنبيه للجميع ]\n{note}\n\n" if note else "[ تنبيه للجميع ]\n\n"
        record_sent(await event.reply(header + " ".join(mentions[:50]), parse_mode="md"))
        return True

    return False


async def process_event(client: TelegramClient, event):
    if event.id in bot_sent_ids:
        return
    text = (event.raw_text or "").strip()
    if not text:
        return

    is_cmd = text.startswith(".") or text.startswith("/")
    is_pending = event.chat_id in pending_chats
    if not is_cmd and not is_pending:
        return

    try:
        if is_cmd and await handle_group_admin(client, event, text):
            return
    except Exception as e:
        record_sent(await event.reply(f"تعذر تنفيذ أمر الإدارة: {e}"))
        return

    # If a companion @BotFather bot is configured, trigger its clickable inline buttons directly!
    low_cmd = text.split()[0].lower()
    if INLINE_BOT_USERNAME and any(low_cmd == p or low_cmd.startswith(p + "@") for p in INLINE_MENU_PREFIXES):
        try:
            inq = await client.inline_query(INLINE_BOT_USERNAME, text)
            if inq and len(inq) > 0:
                sent = await inq[0].click(event.chat_id, reply_to=event.id)
                record_sent(sent)
                return
        except Exception:
            pass

    media_b64 = ""
    media_name = ""
    if is_cmd:
        target_msg = event.message
        if not target_msg.media and event.is_reply:
            replied = await event.get_reply_message()
            if replied and replied.media:
                target_msg = replied
        if target_msg and target_msg.media:
            buf = io.BytesIO()
            await client.download_media(target_msg, file=buf)
            raw = buf.getvalue()
            if raw and len(raw) <= 48 * 1024 * 1024:
                media_b64 = base64.b64encode(raw).decode("ascii")
                fobj = getattr(target_msg, "file", None)
                fname = getattr(fobj, "name", None) if fobj else None
                fext = getattr(fobj, "ext", None) if fobj else None
                media_name = fname or f"file{fext or '.bin'}"

    payload = {
        "text": text,
        "chat_id": str(event.chat_id),
        "media_b64": media_b64,
        "media_name": media_name,
    }
    loop = asyncio.get_running_loop()
    try:
        res = await loop.run_in_executor(None, call_bridge, payload)
    except Exception as e:
        if is_cmd:
            record_sent(await event.reply(f"خطأ في الاتصال بالخادم المحلي: {e}"))
        return

    if not res.get("handled"):
        return

    if res.get("expect_reply"):
        pending_chats.add(event.chat_id)
    else:
        pending_chats.discard(event.chat_id)

    edit_last = bool(res.get("edit_last"))
    if not hasattr(process_event, "last_game_msg"):
        process_event.last_game_msg = {}

    for item in res.get("items") or []:
        kind = item.get("kind")
        caption = item.get("text") or ""
        if kind == "text":
            if edit_last and event.chat_id in process_event.last_game_msg:
                try:
                    await client.edit_message(event.chat_id, process_event.last_game_msg[event.chat_id], caption[:3800])
                    continue
                except Exception:
                    pass
            for i in range(0, len(caption), 3800):
                sent = await event.reply(caption[i:i + 3800])
                record_sent(sent)
                if res.get("expect_reply"):
                    process_event.last_game_msg[event.chat_id] = sent.id
        elif kind == "album":
            for alb_idx, album in enumerate(item.get("albums") or []):
                files = []
                for j, b64 in enumerate(album):
                    bio = io.BytesIO(base64.b64decode(b64))
                    bio.name = f"img_{alb_idx}_{j}.jpg"
                    files.append(bio)
                if files:
                    sent = await client.send_file(
                        event.chat_id,
                        files,
                        caption=caption if alb_idx == 0 else "",
                        reply_to=event.id,
                    )
                    if isinstance(sent, list):
                        for s in sent:
                            record_sent(s)
                    else:
                        record_sent(sent)
        elif item.get("file_b64"):
            raw = base64.b64decode(item["file_b64"])
            bio = io.BytesIO(raw)
            bio.name = item.get("filename") or "file.bin"
            if edit_last and kind == "photo" and event.chat_id in process_event.last_game_msg:
                try:
                    await client.edit_message(event.chat_id, process_event.last_game_msg[event.chat_id], text=caption, file=bio)
                    continue
                except Exception:
                    bio.seek(0)
            kwargs = {"caption": caption, "reply_to": event.id}
            if kind == "voice":
                kwargs["voice_note"] = True
            elif kind == "document":
                kwargs["force_document"] = True
            sent = await client.send_file(event.chat_id, bio, **kwargs)
            record_sent(sent)
            if kind == "photo" and res.get("expect_reply"):
                process_event.last_game_msg[event.chat_id] = sent.id

    if not res.get("expect_reply"):
        process_event.last_game_msg.pop(event.chat_id, None)


async def main():
    if not API_ID or not API_HASH:
        raise SystemExit("TG_API_ID and TG_API_HASH must be set in environment variables")

    client = TelegramClient(SESSION_PATH, API_ID, API_HASH)
    await client.start()
    me = await client.get_me()
    print(f"[Userbot] Connected as {me.first_name} (@{me.username}, id={me.id})")

    @client.on(events.NewMessage())
    async def on_message(event):
        asyncio.create_task(process_event(client, event))

    await client.run_until_disconnected()


if __name__ == "__main__":
    asyncio.run(main())
