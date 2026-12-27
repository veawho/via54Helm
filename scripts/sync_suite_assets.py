#!/usr/bin/env python3
"""
Sync canonical Open-Core design-system assets (omni-ui.css, omni-charts.js, via54-helm.svg, mcg_client.py)
across sibling repos.

IP Isolation Rule:
- Private Core IP (`via54MCG/mcg_core/engine.py`) is NEVER copied into public repositories
  (`via54Helm`, `via54HelmStudio`, `via54HelmPulse`). It may only sync to private `via54HelmGEO`.
"""
import hashlib
import shutil
from pathlib import Path

HELM = Path(__file__).resolve().parent.parent
PARENT = HELM.parent
DS = HELM / "design-system"
MCG_SRC = PARENT / "via54MCG" / "mcg_core" / "engine.py"

UI_TARGETS = [
    HELM / "static",
    PARENT / "via54MCG" / "static",
    PARENT / "via54HelmGEO" / "static",
    PARENT / "via54HelmStudio" / "shared",
    PARENT / "via54HelmPulse" / "shared",
]
OPEN_MCG_CLIENT_TARGETS = [
    PARENT / "via54HelmStudio" / "shared" / "mcg_client.py",
]
PRIVATE_MCG_TARGETS = [
    PARENT / "via54HelmGEO" / "mcg_core.py",
]


def sha256(p: Path) -> str:
    return hashlib.sha256(p.read_bytes()).hexdigest()[:12]


def main():
    for fname in ("omni-ui.css", "omni-charts.js", "via54-helm.svg"):
        src = DS / fname
        for tdir in UI_TARGETS:
            if tdir.parent.exists():
                tdir.mkdir(parents=True, exist_ok=True)
                shutil.copy2(src, tdir / fname)
        print(f"[SYNC UI] {fname} ({sha256(src)}) -> {len(UI_TARGETS)} targets")
    client_src = DS / "mcg_client.py"
    if client_src.exists():
        for dst in OPEN_MCG_CLIENT_TARGETS:
            if dst.parent.exists():
                shutil.copy2(client_src, dst)
        print(f"[SYNC OPEN CLIENT] mcg_client.py ({sha256(client_src)}) -> {len(OPEN_MCG_CLIENT_TARGETS)} public targets")
    if MCG_SRC.exists():
        for dst in PRIVATE_MCG_TARGETS:
            if dst.parent.exists():
                shutil.copy2(MCG_SRC, dst)
        print(f"[SYNC PRIVATE MCG] engine.py ({sha256(MCG_SRC)}) -> {len(PRIVATE_MCG_TARGETS)} private targets ONLY")


if __name__ == "__main__":
    main()
