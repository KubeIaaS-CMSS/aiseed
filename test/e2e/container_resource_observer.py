"""Read resource limits from a run-owned container and its Linux cgroup2.

The optional DinD observer uses the outer daemon only to inspect and read files
inside the explicitly labelled test daemon. It never launches workloads there.
"""
import json
import re

from deployment_replica_fixture import docker, strict
from platform_token_read_revoke import check


def observe(ident, report, cpu_millis, memory_bytes, dind_name, dind_run):
    inspected = json.loads(docker("inspect", ident))[0]
    check(inspected["State"]["Running"] and type(inspected["State"]["Pid"]) is int
          and inspected["State"]["Pid"] > 0, "resource container is not running")
    check(inspected["Config"]["Image"] == report["fixture_deployment_body"]["image"],
          "resource observer target is not this run's image")
    host = inspected["HostConfig"]
    actual = {k: host[k] for k in ("NanoCpus", "Memory", "MemorySwap")}
    strict(actual, {"NanoCpus": cpu_millis * 1000000, "Memory": memory_bytes,
                    "MemorySwap": memory_bytes}, "Docker effective limits")
    check(bool(re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", dind_name or ""))
          and bool(dind_run), "an explicit run-owned DinD observer is required")
    outer = ("--host", "unix:///var/run/docker.sock")
    parent = json.loads(docker(*outer, "inspect", dind_name))[0]
    check(parent["State"]["Running"]
          and parent["Config"].get("Labels", {}).get("aiseed.parity.run") == dind_run,
          "cgroup observer does not have the expected run ownership")
    daemon = docker(*outer, "exec", dind_name, "docker", "--host",
                    "unix:///run/aiseed-e2e/docker.sock", "info", "--format", "{{.ID}}").strip()
    check(daemon == report["docker_daemon"]["id"], "observer and workload Docker daemons differ")
    root = f'/proc/{inspected["State"]["Pid"]}/root/sys/fs/cgroup/'
    names = ("cpu.max", "memory.max", "memory.swap.max")
    values = docker(*outer, "exec", dind_name, "cat", *(root + name for name in names)).splitlines()
    check(len(values) == 3, "incomplete kernel resource observation")
    kernel = dict(zip(names, values))
    quota, period = kernel["cpu.max"].split()
    check(period.isdigit() and int(period) > 0, "invalid kernel CPU period")
    if cpu_millis:
        check(quota.isdigit() and int(quota) * 1000 == int(period) * cpu_millis,
              "kernel CPU quota does not enforce the configured limit")
    else:
        check(quota == "max", "kernel CPU quota is unexpectedly limited")
    strict(kernel["memory.max"], str(memory_bytes) if memory_bytes else "max", "kernel memory limit")
    strict(kernel["memory.swap.max"], "0" if memory_bytes else "max", "kernel extra swap limit")
    return {"container_id": ident, "docker": actual, "kernel": kernel}
