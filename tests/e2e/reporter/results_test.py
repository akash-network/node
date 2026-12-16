import json
from pathlib import Path
import tempfile
import unittest

from results import require_passes


class ResultsTest(unittest.TestCase):
    def setUp(self):
        cache = Path(__file__).resolve().parents[3] / ".cache/tests"
        cache.mkdir(parents=True, exist_ok=True)
        self.directory = tempfile.TemporaryDirectory(
            prefix="reporter-results-", dir=cache
        )
        self.addCleanup(self.directory.cleanup)
        self.path = Path(self.directory.name) / "results.json"

    def write(self, events):
        self.path.write_text("".join(json.dumps(event) + "\n" for event in events))

    def test_complete(self):
        self.write(
            [
                {"Action": "pass", "Test": "TestRemoteAgainstKMS/secp"},
                {"Action": "pass", "Test": "TestRemoteAgainstKMS"},
                {"Action": "pass", "Package": "signer"},
            ]
        )
        require_passes(self.path, ["TestRemoteAgainstKMS", "TestRemoteAgainstKMS/secp"])

    def test_missing_or_renamed_test(self):
        for events in [
            [],
            [{"Action": "pass", "Package": "signer"}],
            [{"Action": "pass", "Test": "TestRenamed"}],
        ]:
            with self.subTest(events=events):
                self.write(events)
                with self.assertRaisesRegex(ValueError, "no PASS"):
                    require_passes(self.path, ["TestRemoteAgainstKMS"])

    def test_failure_or_skip_cannot_hide_behind_parent_pass(self):
        for action in ["fail", "skip"]:
            with self.subTest(action=action):
                self.write(
                    [
                        {"Action": action, "Test": "TestRemoteAgainstKMS/secp"},
                        {"Action": "pass", "Test": "TestRemoteAgainstKMS"},
                    ]
                )
                with self.assertRaisesRegex(ValueError, action):
                    require_passes(self.path, ["TestRemoteAgainstKMS"])

    def test_package_failure(self):
        self.write(
            [
                {"Action": "pass", "Test": "TestRemoteAgainstKMS"},
                {"Action": "fail", "Package": "signer"},
            ]
        )
        with self.assertRaisesRegex(ValueError, "fail"):
            require_passes(self.path, ["TestRemoteAgainstKMS"])

    def test_invalid_result(self):
        for data in ["not json\n", "[]\n", '{"Action":']:
            with self.subTest(data=data):
                self.path.write_text(data)
                with self.assertRaisesRegex(ValueError, "invalid test"):
                    require_passes(self.path, ["TestRemoteAgainstKMS"])


if __name__ == "__main__":
    unittest.main()
