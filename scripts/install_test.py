import os
from pathlib import Path
import subprocess
import tempfile
import unittest


class InstallTest(unittest.TestCase):
    def test_install_is_relocatable_and_uninstall_preserves_other_files(self):
        with tempfile.TemporaryDirectory(prefix="skald-install-") as tmp:
            prefix = Path(tmp) / "first"
            subprocess.run(["make", "install", f"PREFIX={prefix}"], check=True)
            self.assertTrue((prefix / "bin/skald").is_file())
            moved = Path(tmp) / "moved"
            prefix.rename(moved)
            binary = moved / "bin/skald"
            dynamic = subprocess.check_output(["readelf", "-d", binary], text=True)
            self.assertIn("$ORIGIN/../lib/skald", dynamic)
            cache = subprocess.check_output(["go", "env", "GOMODCACHE"], text=True).strip()
            self.assertNotIn(cache, dynamic)
            self.assertIn("Exec=skald gui", (moved / "share/applications/skald.desktop").read_text())
            for lib in ("libonnxruntime.so", "libsherpa-onnx-c-api.so", "libsherpa-onnx-cxx-api.so"):
                path = moved / "lib/skald" / lib
                dynamic = subprocess.check_output(["readelf", "-d", path], text=True)
                self.assertIn("[$ORIGIN]", dynamic)
                self.assertNotIn(cache, dynamic)
            env = dict(os.environ)
            env.pop("LD_LIBRARY_PATH", None)
            result = subprocess.run([binary, "-version"], env=env, cwd="/tmp", capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertTrue(result.stdout.strip())
            keep = moved / "lib/skald/keep.txt"
            keep.write_text("unrelated")
            subprocess.run(["make", "uninstall", f"PREFIX={moved}"], check=True)
            self.assertFalse(binary.exists())
            self.assertEqual(keep.read_text(), "unrelated")


if __name__ == "__main__":
    unittest.main()
