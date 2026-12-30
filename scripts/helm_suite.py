#!/usr/bin/env python3
"""
via54Helm 5-Repo Free-Assembly Orchestrator.
Run all 5 repos together OR cherry-pick any subset:
  python scripts/helm_suite.py --only hub,geo,mcg
"""
import argparse, subprocess, sys, time
from pathlib import Path

HELM = Path(__file__).resolve().parent.parent
PARENT = HELM.parent


def main():
    ap = argparse.ArgumentParser(description="via54Helm 5-Repo Free-Assembly Orchestrator")
    ap.add_argument("--only", default="hub,studio,dispatch,pulse,geo,leads,roi,mcg")
    ap.add_argument("--data-dir", default=str(HELM / "data"))
    ap.add_argument("--socialroi-dir", default=str(PARENT / "via54SocialROIPro"))
    args = ap.parse_args()
    want = {x.strip().lower() for x in args.only.split(",") if x.strip()}
    data = Path(args.data_dir)
    (data / "hub").mkdir(parents=True, exist_ok=True)
    hub_bin = HELM / "bin" / ("via54-helm.exe" if sys.platform == "win32" else "via54-helm-linux-amd64")
    procs = []
    if "hub" in want and hub_bin.exists():
        procs.append(subprocess.Popen([str(hub_bin), "-host", "127.0.0.1", "-port", "8100", "-data-dir", str(data / "hub")]))
        time.sleep(0.8)
    hub_url = "http://127.0.0.1:8100" if "hub" in want else ""
    def _svc(rel_monorepo: str, sibling: str) -> str:
        local = HELM / rel_monorepo
        return str(local if local.is_file() else (PARENT / sibling))

    specs = [
        ("studio",   [sys.executable, _svc("services/studio/composer/server.py", "via54HelmStudio/composer/server.py"), "--port", "8101", "--db", str(data / "composer.db"), "--hub-url", hub_url]),
        ("dispatch", [sys.executable, _svc("services/studio/dispatch/server.py", "via54HelmStudio/dispatch/server.py"), "--port", "8102", "--db", str(data / "dispatch.db"), "--hub-url", hub_url]),
        ("leads",    [sys.executable, _svc("services/pulse/leads/server.py",     "via54HelmPulse/leads/server.py"),     "--port", "8105", "--db", str(data / "leads.db"),    "--hub-url", hub_url]),
        ("pulse",    [sys.executable, _svc("services/pulse/pulse/server.py",     "via54HelmPulse/pulse/server.py"),     "--port", "8103", "--db", str(data / "pulse.db"),    "--hub-url", hub_url, "--leads-url", "http://127.0.0.1:8105"]),
        ("geo",      [sys.executable, _svc("geo_radar/server.py",                "via54MCG/geo_radar/server.py"),         "--port", "8104", "--db", str(data / "geo_lab.db"),  "--hub-url", hub_url]),
        ("roi",      [sys.executable, str(HELM / "bridges" / "socialroi-pro" / "server.py"),                              "--port", "8106", "--socialroi-dir", args.socialroi_dir, "--hub-url", hub_url]),
        ("mcg",      [sys.executable, str(PARENT / "via54MCG" / "server.py"),                                             "--port", "8107", "--db", str(data / "mcg_engine.db"), "--hub-url", hub_url]),
    ]
    for name, cmd in specs:
        if name in want and Path(cmd[1]).exists():
            procs.append(subprocess.Popen(cmd))
    print(f"[via54Helm] Running {len(procs)} processes ({','.join(sorted(want))}). Ctrl+C to stop.")
    try:
        while True:
            time.sleep(1)
    except KeyboardInterrupt:
        for p in procs:
            p.terminate()


if __name__ == "__main__":
    main()
