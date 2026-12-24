"""Contract for the native 200万 → 400万 callback interruption fixture.

The initial 200万 comes from the saved default plan. Asking for a particular
limit in the greeting would instead exercise a custom quote from the outset.
A run still needs playback evidence of *both* cuts and the actual limits.
"""

import hashlib
import json
from pathlib import Path
import unittest


HERE = Path(__file__).resolve().parent
CONFIG = HERE / "revised-quote.json"


class RevisedQuoteTest(unittest.TestCase):
    def setUp(self):
        self.scenario = json.loads(CONFIG.read_bytes())

    def test_capture_receipt_pins_exact_scenario_bytes(self):
        plan = json.loads((HERE / "revised-quote.plan.json").read_bytes())
        self.assertEqual(self.scenario["id"], CONFIG.stem)
        self.assertEqual(plan, [{
            "scenario": CONFIG.stem,
            "trial": 1,
            "take": "trial",
            "config_sha256": hashlib.sha256(CONFIG.read_bytes()).hexdigest(),
        }])

    def test_keep_native_patient_caller_settings(self):
        previous = json.loads((HERE / "nested-burst.json").read_bytes())
        for key in ("answer_delay_ms", "idle_timeout_ms", "ordinary_reply_quiet_ms",
                    "max_duration_ms", "max_remote_turns", "hangup_after_goal"):
            with self.subTest(key=key):
                self.assertEqual(self.scenario[key], previous[key])

    def test_confirm_only_after_the_change_and_its_reply(self):
        change, confirm, question = self.scenario["actions"]
        self.assertEqual(change["trigger"], "connected")
        self.assertGreater(change["after_ms"], 0)
        self.assertTrue(change["require_remote_speaking"])
        self.assertIn("三者险改成四百万", change["text"])
        self.assertEqual(confirm["requires_played"], change["id"])
        self.assertEqual(confirm["trigger"], "remote_speech_ended")
        self.assertFalse(confirm["require_remote_speaking"])
        self.assertIn("其他都不变", confirm["text"])
        self.assertEqual(question["trigger"], "remote_phrase_heard")
        self.assertIn(question["phrase"], confirm["text"])
        self.assertTrue(question["require_remote_speaking"])
        self.assertEqual(question["occurrence"], 1)
        self.assertEqual(question["after_ms"], 0)
        self.assertEqual(question["text"], "免赔额是什么意思？")

    def test_default_quote_and_unprompted_recovery(self):
        self.assertNotRegex(self.scenario["greeting"], "三者|万|保额")
        spoken = [self.scenario["greeting"]]
        for action in self.scenario["actions"]:
            self.assertEqual(action["kind"], "speak")
            spoken.append(action["text"])
        for text in spoken:
            self.assertNotRegex(text, "明细|保障范围|继续|接着|说完|再讲|未完")


if __name__ == "__main__":
    unittest.main()
