"""The same saved context and caller patience drive both native replays."""
import hashlib
import json
from pathlib import Path
import unittest

HERE = Path(__file__).resolve().parent


class SmoothQuoteTest(unittest.TestCase):
    def load(self, name):
        raw = (HERE / (name + ".json")).read_bytes()
        scenario = json.loads(raw)
        self.assertEqual(scenario["id"], name)
        self.assertEqual(json.loads((HERE / (name + ".plan.json")).read_bytes()), [{
            "scenario": name, "trial": 1, "take": "trial",
            "config_sha256": hashlib.sha256(raw).hexdigest(),
        }])
        reference = json.loads((HERE / "revised-quote.json").read_bytes())
        for setting in ("answer_delay_ms", "idle_timeout_ms", "ordinary_reply_quiet_ms"):
            self.assertEqual(scenario[setting], reference[setting])
        return scenario

    def test_duration_then_clear_price_request(self):
        scenario = self.load("smooth-quote")
        self.assertIn("多少天", scenario["greeting"])
        repair, = scenario["actions"]
        self.assertEqual(repair["text"], "我知道，我说多少钱？")
        self.assertNotIn("默认", scenario["greeting"] + repair["text"])
        self.assertFalse(repair["require_remote_speaking"])

    def test_busy_caller_interrupts_once(self):
        scenario = self.load("smooth-close")
        close, = scenario["actions"]
        self.assertTrue(close["require_remote_speaking"])
        self.assertIn("忙", close["text"])
        self.assertNotIn("继续", close["text"])

    def test_purchase_question_precedes_channel_suggestions(self):
        scenario = self.load("purchase-check")
        repair, = scenario["actions"]
        self.assertIn("怎么购买", scenario["greeting"])
        self.assertIn("怎么购买", repair["text"])
        for word in ("微信", "小程序", "链接", "页面"):
            self.assertNotIn(word, scenario["greeting"] + repair["text"])
        self.assertEqual(repair["trigger"], "connected")
        self.assertFalse(scenario["hangup_after_goal"])
