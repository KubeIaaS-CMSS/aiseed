"""The resource browser's kernel observer must reject misleading evidence."""
import json
import unittest
from unittest.mock import patch

import container_resource_observer as observer


class KernelObserver(unittest.TestCase):
    def observe(self, *, quota="150000 100000", memory="268435456", swap="0",
                label="owned-run", daemon="inner-daemon", running=True):
        inspected = {"State": {"Running": running, "Pid": 123},
                     "Config": {"Image": "aiseed/e2e-replicas:owned"},
                     "HostConfig": {"NanoCpus": 1500000000, "Memory": 268435456,
                                    "MemorySwap": 268435456}}
        report = {"docker_daemon": {"id": "inner-daemon"},
                  "fixture_deployment_body": {"image": "aiseed/e2e-replicas:owned"}}
        def run(*arguments, **kwargs):
            args = list(arguments)
            if args[:2] == ["inspect", "container-id"]:
                return json.dumps([inspected])
            if args[:2] == ["--host", "unix:///var/run/docker.sock"]:
                if args[2] == "inspect":
                    return json.dumps([{"Config": {"Labels": {"aiseed.parity.run": label}},
                                        "State": {"Running": True}}])
                if args[2:] == ["exec", "owned-dind", "docker", "--host",
                                "unix:///run/aiseed-e2e/docker.sock", "info", "--format", "{{.ID}}"]:
                    return daemon
                expected = ["exec", "owned-dind", "cat", "/proc/123/root/sys/fs/cgroup/cpu.max",
                            "/proc/123/root/sys/fs/cgroup/memory.max",
                            "/proc/123/root/sys/fs/cgroup/memory.swap.max"]
                self.assertEqual(args[2:], expected)
                return "\n".join([quota, memory, swap]) + "\n"
            self.fail("unexpected Docker observation: " + repr(args))
        with patch.object(observer, "docker", side_effect=run):
            return observer.observe("container-id", report, 1500, 268435456,
                                    "owned-dind", "owned-run")

    def test_exact_kernel_and_runtime_values(self):
        self.assertEqual(self.observe()["kernel"], {
            "cpu.max": "150000 100000", "memory.max": "268435456", "memory.swap.max": "0"})

    def test_each_wrong_kernel_limit_fails(self):
        for wrong in ({"quota": "max 100000"}, {"quota": "100000 100000"},
                      {"memory": "max"}, {"swap": "268435456"}):
            with self.subTest(wrong=wrong), self.assertRaises(AssertionError):
                self.observe(**wrong)

    def test_foreign_observer_or_daemon_fails(self):
        for wrong in ({"label": "foreign"}, {"daemon": "foreign"}, {"running": False}):
            with self.subTest(wrong=wrong), self.assertRaises(AssertionError):
                self.observe(**wrong)


if __name__ == "__main__":
    unittest.main()
