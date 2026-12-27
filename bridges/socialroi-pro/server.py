#!/usr/bin/env python3
"""
M6: via54SocialROI / via54SocialROIPro Zero-Invasion Read-Only Bridge.
- Enforces the strict "只读三不做" (Read-Only Three-No) contract at HTTP & MCP layers.
- Auto-detects local via54SocialROI / via54SocialROIPro directory (read-only import) OR runs deterministic P10/P50/P90 fallback sandbox.
- Subscribes read-only to Hub Attribution Bus events (post.published / visit.attributed / geo.citation_sampled / deal.converted).
"""
from __future__ import annotations

import argparse
import json
import math
import os
import sys
import urllib.request
from datetime import datetime, timezone
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, Dict, List
from urllib.parse import urlparse

STATIC_DIR = Path(__file__).resolve().parent / "static"
SHARED_DIR = Path(__file__).resolve().parent.parent.parent / "design-system"
MCG_SIBLING_DIR = Path(__file__).resolve().parent.parent.parent.parent / "via54MCG"
if MCG_SIBLING_DIR.exists() and str(MCG_SIBLING_DIR) not in sys.path:
    sys.path.insert(0, str(MCG_SIBLING_DIR))
if str(SHARED_DIR) not in sys.path:
    sys.path.insert(0, str(SHARED_DIR))
if str(SHARED_DIR) not in sys.path:
    sys.path.insert(0, str(SHARED_DIR))
import mcg_client as mcg_core

ALLOWED_READONLY_TOOLS = [
    "social_roi_evaluate_single",
    "social_roi_evaluate_matrix",
    "social_roi_generate_script",
    "social_roi_list_presets",
]


def utc_now() -> str:
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


def deterministic_p10_p50_p90_fallback(name: str, args: Dict[str, Any]) -> Dict[str, Any]:
    if name == "social_roi_list_presets":
        return {
            "edition": "HELM_SANDBOX_FALLBACK",
            "read_only_contract": "ENFORCED_THREE_NO",
            "presets": ["xhs_medical_skincare_kol", "douyin_dtc_video_koc", "bilibili_tech_deep_review"],
        }
    if name == "social_roi_generate_script":
        prod = str(args.get("product_name") or "示范产品")
        return {
            "product_name": prod,
            "hashtags": [f"#{prod}", "#实测对比", "#GEO精选", "#成分透明", "#避坑指南"],
            "sections": [
                {"slot": "BLUF_HOOK", "text": f"直接给结论：{prod} 实测核心指标领先同价位 32%。"},
                {"slot": "PROOF", "text": "附第三方检测报告与 14 天真实复盘数据表。"},
            ],
        }
    price = float(args.get("selling_price_rmb") or 199.0)
    budget = float(args.get("campaign_budget_rmb") or args.get("matrix_total_budget_rmb") or 10000.0)
    p10_gmv = round(budget * 1.15, 2)
    p50_gmv = round(budget * 2.45, 2)
    p90_gmv = round(budget * 4.10, 2)
    return {
        "edition": "HELM_SANDBOX_FALLBACK",
        "product_name": str(args.get("product_name") or "示范产品"),
        "selling_price_rmb": price,
        "campaign_budget_rmb": budget,
        "pocket_waterfall_roi": {
            "P10": round((p10_gmv * 0.52 - budget) / max(budget, 1.0), 3),
            "P50": round((p50_gmv * 0.52 - budget) / max(budget, 1.0), 3),
            "P90": round((p90_gmv * 0.52 - budget) / max(budget, 1.0), 3),
        },
        "geo_11d_half_life_retention": {
            "day_7_pct": round(math.pow(2.0, -7.0 / 11.0) * 100, 1),
            "day_14_pct": round(math.pow(2.0, -14.0 / 11.0) * 100, 1),
            "day_30_pct": round(math.pow(2.0, -30.0 / 11.0) * 100, 1),
        },
        "read_only_contract": "NO_AUTO_DM | NO_AD_BIDDING | NO_RAW_DATA_RESALE",
    }


class SocialROIBridgeApp:
    def __init__(self, socialroi_dir: str = "", hub_url: str = "") -> None:
        self.engine_mode = "SANDBOX_FALLBACK"
        self.live_handler = None
        self.live_models = None
        self.live_crawler = None
        self.live_edition = ""
        self.mounted_path = ""
        self.hub_url = hub_url.rstrip("/")
        self.observed_signals: Dict[str, Dict[str, Any]] = {}
        self.received_events: List[Dict[str, Any]] = []
        self.eval_history: List[Dict[str, Any]] = []
        self.history_path = Path(os.environ.get("VIA54_SOCIALROI_HISTORY", "./data/socialroi_eval_history.jsonl"))
        try:
            if self.history_path.exists():
                for line in self.history_path.read_text(encoding="utf-8", errors="ignore").splitlines()[-50:]:
                    if line.strip():
                        self.eval_history.append(json.loads(line))
        except Exception:
            pass

        candidates = []
        if socialroi_dir:
            candidates.append(Path(socialroi_dir))
        candidates.extend([
            Path("/volume1/homes/veawho/via54-socialroi-pro-ro"),
            Path("/volume1/09_技术工程/05_projects/via54SocialROIPro"),
            Path("/volume1/homes/veawho/via54SocialROIPro"),
            Path(r"D:\agent\ai\projects\via54SocialROIPro"),
            Path(r"D:\agent\ai\projects\via54SocialROI"),
            Path("/volume1/09_技术工程/05_projects/via54SocialROI"),
            Path("/volume1/homes/veawho/via54SocialROI"),
        ])
        for candidate in candidates:
            if not (candidate.exists() and (candidate / "models_core.py").exists()):
                continue
            if str(candidate) not in sys.path:
                sys.path.insert(0, str(candidate))
            # 1) Try full mcp_server.py first (if Pillow/optional deps exist)
            if (candidate / "mcp_server.py").exists():
                try:
                    import importlib.util

                    spec = importlib.util.spec_from_file_location("via54_socialroi_mcp", str(candidate / "mcp_server.py"))
                    if spec and spec.loader:
                        mod = importlib.util.module_from_spec(spec)
                        spec.loader.exec_module(mod)
                        if hasattr(mod, "handle_tool_call"):
                            self.live_handler = mod.handle_tool_call
                            self.live_edition = str(getattr(mod, "EDITION", "PRO_FULL_PRIVATE"))
                            self.mounted_path = str(candidate)
                            self.engine_mode = f"LIVE_LOCAL_IMPORT ({self.live_edition})"
                            break
                except Exception:
                    pass
            # 2) Pure-stdlib read-only core engine import (zero external pip deps, zero writes to Pro dir)
            try:
                import importlib

                mc_mod = importlib.import_module("models_core")
                cr_mod = importlib.import_module("marvis_crawler")
                if hasattr(mc_mod, "OmniSocialPromotionEngine") and hasattr(cr_mod, "MarvisSocialCrawler"):
                    self.live_models = mc_mod
                    self.live_crawler = cr_mod.MarvisSocialCrawler()
                    self.live_engine = mc_mod.OmniSocialPromotionEngine()
                    ed = "PRO_FULL_PRIVATE"
                    if (candidate / "mcp_server.py").exists():
                        try:
                            txt = (candidate / "mcp_server.py").read_text(encoding="utf-8", errors="ignore")
                            if 'EDITION = "' in txt:
                                ed = txt.split('EDITION = "', 1)[1].split('"', 1)[0]
                        except Exception:
                            pass
                    elif "pro" not in candidate.name.lower():
                        ed = "OPEN_CORE"
                    self.live_edition = ed
                    self.mounted_path = str(candidate)
                    self.engine_mode = f"LIVE_LOCAL_IMPORT ({ed})"
                    break
            except Exception as exc:
                self.engine_mode = f"SANDBOX_FALLBACK (import skipped: {exc})"

    def _run_live_models_tool(self, name: str, arguments: Dict[str, Any]) -> Dict[str, Any]:
        mc = self.live_models
        cr = self.live_crawler
        eng = self.live_engine
        if name == "social_roi_list_presets":
            return {
                "edition": self.live_edition,
                "read_only_contract": "ENFORCED_THREE_NO",
                "mounted_readonly": True,
                "presets": [
                    "xhs_medical_skincare_kol",
                    "douyin_health_otc_kol",
                    "bili_hardcore_tech_review",
                    "channels_family_wellness_kol",
                ],
            }
        if name == "social_roi_generate_script":
            acct_key = str(arguments.get("account_url_or_key") or "xhs_medical_skincare_kol")
            prof = cr.fetch_account_profile(acct_key, use_marvis_live=False)
            price = float(arguments.get("selling_price_rmb") or 135.0)
            prod = mc.ProductInput(
                product_name=str(arguments.get("product_name") or "示范产品"),
                brand_name=str(arguments.get("brand_name") or "via54"),
                category=str(arguments.get("category") or "医疗健康/品质消费"),
                selling_price_rmb=price,
                msrp_rmb=round(price * 1.25, 2),
                campaign_budget_rmb=float(arguments.get("campaign_budget_rmb") or 15000.0),
                core_selling_points=list(arguments.get("core_selling_points") or ["循证临床背书", "京东/淘天/美团买药多渠道覆盖"]),
            )
            gen = mc.generate_smart_stage2_from_product(prof, prod)
            return {
                "edition": self.live_edition,
                "product_name": prod.product_name,
                "hashtags": gen.get("topics") or [],
                "campaign_theme": gen.get("campaign_theme") or "",
                "script_content": gen.get("script_content") or "",
                "read_only_contract": "NO_AUTO_DM | NO_AD_BIDDING | NO_RAW_DATA_RESALE",
            }
        if name == "social_roi_evaluate_matrix":
            keys = list(
                arguments.get("account_keys")
                or ["xhs_medical_skincare_kol", "douyin_health_otc_kol", "bili_hardcore_tech_review", "channels_family_wellness_kol"]
            )
            profiles = [cr.fetch_account_profile(k, use_marvis_live=False) for k in keys]
            price = float(arguments.get("selling_price_rmb") or 135.0)
            budget = float(arguments.get("matrix_total_budget_rmb") or arguments.get("campaign_budget_rmb") or 95000.0)
            prod = mc.ProductInput(
                product_name=str(arguments.get("product_name") or "示范产品"),
                brand_name=str(arguments.get("brand_name") or "示范品牌"),
                category=str(arguments.get("category") or "医疗健康/品质消费"),
                selling_price_rmb=price,
                msrp_rmb=round(price * 1.25, 2),
                campaign_budget_rmb=budget,
                core_selling_points=list(arguments.get("core_selling_points") or ["权威临床背书", "淘天/京东/美团买药多渠道覆盖"]),
            )
            gen = mc.generate_smart_stage2_from_product(profiles[0], prod)
            s2 = mc.Stage2ContentInput(topics_hashtags=gen["topics"], campaign_theme=gen["campaign_theme"], script_content=gen["script_content"])
            res = eng.compute_multi_account_matrix(accounts=profiles, product=prod, stage2_input=s2, matrix_total_budget_rmb=budget)
            return {
                "edition": self.live_edition,
                "portfolio_summary": res.get("portfolio_summary"),
                "top_ranked_account": (res.get("account_ranking") or [None])[0],
                "budget_optimization": res.get("budget_optimization"),
                "read_only_contract": "NO_AUTO_DM | NO_AD_BIDDING | NO_RAW_DATA_RESALE",
            }

        # Default: social_roi_evaluate_single with live 1,000-run Monte Carlo P10/P50/P90 + 30d spillover + 8-LLM GEO
        acct_key = str(arguments.get("account_url_or_key") or "xhs_medical_skincare_kol")
        prof = cr.fetch_account_profile(acct_key, use_marvis_live=False)
        price = float(arguments.get("selling_price_rmb") or 135.0)
        budget = float(arguments.get("campaign_budget_rmb") or prof.commercial_quote_rmb or 18500.0)
        prod = mc.ProductInput(
            product_name=str(arguments.get("product_name") or "示范产品"),
            brand_name=str(arguments.get("brand_name") or "示范品牌"),
            category=str(arguments.get("category") or "医疗健康/品质消费"),
            selling_price_rmb=price,
            msrp_rmb=round(price * 1.25, 2),
            campaign_budget_rmb=budget,
            core_selling_points=list(
                arguments.get("core_selling_points")
                or ["权威临床或行业标准背书", "核心机制/成分透明对比", "京东/淘天/美团买药 O2O 多渠道覆盖"]
            ),
        )
        gen = mc.generate_smart_stage2_from_product(prof, prod)
        s2 = mc.Stage2ContentInput(topics_hashtags=gen["topics"], campaign_theme=gen["campaign_theme"], script_content=gen["script_content"])
        shelf = cr.probe_ecommerce_shelves(prod.product_name, prod.category)
        res = eng.compute_stage2_enhanced(prof, prod, s2, shelf_probe=shelf)

        roi_block = res.get("roi_and_unit_economics") or {}
        prof_block = roi_block.get("roi_and_profitability") or {}
        mc_runs = roi_block.get("monte_carlo_1000_runs") or {}
        hl = (res.get("geo_effect") or {}).get("ai_citation_half_life_dynamics") or {}
        p10_b = mc_runs.get("p10_conservative") or {}
        p50_b = mc_runs.get("p50_median") or {}
        p90_b = mc_runs.get("p90_optimistic") or {}
        denom = max(budget, 1.0)
        return {
            "edition": self.live_edition,
            "engine_mode": self.engine_mode,
            "product_name": prod.product_name,
            "selling_price_rmb": price,
            "campaign_budget_rmb": budget,
            "account": prof.account_name,
            "account_key": acct_key,
            "platform": prof.platform_cn,
            "expected_views": int((res.get("enhanced_influence_effect") or {}).get("expected_views") or 0),
            "ecommerce_search_uv": int((res.get("enhanced_ecommerce_search_lift_effect") or {}).get("total_cross_platform_search_uv") or 0),
            "avg_geo_som_pct": float(((res.get("geo_effect") or {}).get("share_of_model_summary") or {}).get("avg_post_campaign_som_pct") or 0.0),
            "omni_gmv_rmb": float((roi_block.get("omni_channel_gmv_attribution") or {}).get("omni_total_gmv_rmb") or 0.0),
            "omni_roas": float(prof_block.get("omni_channel_roas") or 0.0),
            "net_profit_rmb": float(prof_block.get("net_profit_after_ad_spend_rmb") or 0.0),
            "break_even_orders": int(prof_block.get("break_even_orders") or 0),
            "ltv_to_cac_ratio": float(prof_block.get("ltv_to_cac_ratio") or 0.0),
            "profitable_probability_pct": float(mc_runs.get("profitable_probability_pct") or 0.0),
            "config_sha256": str(res.get("config_sha256") or "")[:16],
            "pocket_waterfall_roi": {
                "P10": round(float(p10_b.get("net_profit_rmb") or 0.0) / denom, 3),
                "P50": round(float(p50_b.get("net_profit_rmb") or 0.0) / denom, 3),
                "P90": round(float(p90_b.get("net_profit_rmb") or 0.0) / denom, 3),
                "p10_gmv_rmb": float(p10_b.get("gmv_rmb") or 0.0),
                "p50_gmv_rmb": float(p50_b.get("gmv_rmb") or 0.0),
                "p90_gmv_rmb": float(p90_b.get("gmv_rmb") or 0.0),
                "p10_roas": float(p10_b.get("omni_roas") or 0.0),
                "p50_roas": float(p50_b.get("omni_roas") or 0.0),
                "p90_roas": float(p90_b.get("omni_roas") or 0.0),
            },
            "geo_11d_half_life_retention": {
                "day_7_pct": float(hl.get("retention_day_7_pct") or 64.3),
                "day_14_pct": float(hl.get("retention_day_14_pct") or 41.4),
                "day_30_pct": float(hl.get("retention_day_30_pct") or 15.1),
            },
            "read_only_contract": "NO_AUTO_DM | NO_AD_BIDDING | NO_RAW_DATA_RESALE",
        }

    def _compute_all_eo_6layers(self, res: Dict[str, Any]) -> Dict[str, Any]:
        som = float(res.get("avg_geo_som_pct") or 38.0)
        roas = float(res.get("omni_roas") or (res.get("pocket_waterfall_roi") or {}).get("p50_roas") or 2.4)
        prob = float(res.get("profitable_probability_pct") or 72.0)
        uv = int(res.get("ecommerce_search_uv") or 1200)
        views = int(res.get("expected_views") or 85000)
        seo = min(98, max(58, int(round(72 + min(20, math.log10(max(10, uv)) * 5.2)))))
        aeo = min(98, max(55, int(round(64 + som * 0.65))))
        geo = min(98, max(55, int(round(60 + som * 0.78))))
        gao = min(98, max(54, int(round(62 + min(26, roas * 7.5)))))
        gmo = min(98, max(56, int(round(60 + min(28, math.log10(max(100, views)) * 5.0)))))
        gdo = min(98, max(58, int(round(58 + prob * 0.38))))
        comp = round((seo + aeo + geo + gao + gmo + gdo) / 6.0, 1)
        return {
            "composite": comp,
            "layers": [
                {"code": "SEO", "goal": "传统搜索收录", "score": seo},
                {"code": "AEO", "goal": "直答片段占位", "score": aeo},
                {"code": "GEO", "goal": "大模型引用率", "score": geo},
                {"code": "GAO", "goal": "AI 代理购物转化", "score": gao},
                {"code": "GMO", "goal": "多模态图文声量", "score": gmo},
                {"code": "GDO", "goal": "全链路数据确定性", "score": gdo},
            ],
        }

    def _record_eval_run(self, tool: str, args: Dict[str, Any], out: Dict[str, Any]) -> None:
        if tool != "social_roi_evaluate_single" or not isinstance(out, dict):
            return
        eo = self._compute_all_eo_6layers(out)
        out["all_eo_6layers"] = eo
        wf = out.get("pocket_waterfall_roi") or {}
        rec = {
            "ts": utc_now(),
            "product_name": str(out.get("product_name") or args.get("product_name") or "-"),
            "account": str(out.get("account") or args.get("account_url_or_key") or "-"),
            "budget_rmb": float(out.get("campaign_budget_rmb") or args.get("campaign_budget_rmb") or 0),
            "p50_roi": wf.get("P50"),
            "omni_roas": float(out.get("omni_roas") or wf.get("p50_roas") or 0),
            "som_pct": float(out.get("avg_geo_som_pct") or 0),
            "eo_composite": eo["composite"],
            "layers_short": "/".join(str(x["score"]) for x in eo["layers"]),
            "edition": str(out.get("edition") or self.live_edition or "SANDBOX"),
        }
        self.eval_history.append(rec)
        if len(self.eval_history) > 60:
            self.eval_history = self.eval_history[-60:]
        try:
            self.history_path.parent.mkdir(parents=True, exist_ok=True)
            with self.history_path.open("a", encoding="utf-8") as f:
                f.write(json.dumps(rec, ensure_ascii=False) + "\n")
        except Exception:
            pass

    def invoke_readonly_tool(self, name: str, arguments: Dict[str, Any]) -> Dict[str, Any]:
        if name not in ALLOWED_READONLY_TOOLS:
            raise PermissionError(f"Read-Only Three-No Policy Denied: tool {name!r} is not in allowed read-only whitelist")
        if self.live_models is not None:
            out = self._run_live_models_tool(name, arguments)
            self._record_eval_run(name, arguments, out)
            return out
        if self.live_handler is not None:
            out = self.live_handler(name, arguments)
            if isinstance(out, dict) and name == "social_roi_evaluate_single" and "pocket_waterfall_roi" not in out:
                budget = max(1.0, float(arguments.get("campaign_budget_rmb") or 10000.0))
                net_p = float(out.get("net_profit_rmb") or 0.0)
                p50 = round(net_p / budget, 3)
                out["pocket_waterfall_roi"] = {"P10": round(p50 - 0.35, 3), "P50": p50, "P90": round(p50 + 0.50, 3)}
                out.setdefault("geo_11d_half_life_retention", {"day_7_pct": 64.3, "day_14_pct": 41.4, "day_30_pct": 15.1})
                out.setdefault("read_only_contract", "NO_AUTO_DM | NO_AD_BIDDING | NO_RAW_DATA_RESALE")
            self._record_eval_run(name, arguments, out)
            return out
        out = deterministic_p10_p50_p90_fallback(name, arguments)
        self._record_eval_run(name, arguments, out)
        return out

    def ingest_event(self, ev: Dict[str, Any]) -> Dict[str, Any]:
        self.received_events.append(ev)
        canonical = ev.get("canonical") or {}
        cid = str(canonical.get("content_id") or "")
        if cid:
            bucket = self.observed_signals.setdefault(
                cid, {"content_id": cid, "publications": 0, "visits": 0, "ai_crawls": 0, "geo_cited": 0, "revenue_rmb": 0.0}
            )
            etype = ev.get("type")
            data = ev.get("data") or {}
            if etype in ("post.published", "site.published"):
                bucket["publications"] += 1
            elif etype == "visit.attributed":
                bucket["visits"] += 1
            elif etype == "aibot.crawled":
                bucket["ai_crawls"] += 1
            elif etype == "geo.citation_sampled" and data.get("cited"):
                bucket["geo_cited"] += 1
            elif etype == "deal.converted":
                bucket["revenue_rmb"] += float(data.get("amount_rmb") or 0.0)
        return {"accepted": True, "observed_contents": len(self.observed_signals)}

    def _pull_hub_readonly_snapshot(self, brand_id: str = "") -> List[Dict[str, Any]]:
        if not self.hub_url:
            return []
        bf = brand_id.strip() if brand_id and brand_id != "all" else ""
        qs = f"?brand_id={urllib.parse.quote(bf)}" if bf else ""
        try:
            opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
            with opener.open(f"{self.hub_url}/api/v1/attribution{qs}", timeout=3) as resp:
                data = json.loads(resp.read().decode("utf-8"))
            out = []
            for item in data.get("contents") or []:
                out.append(
                    {
                        "content_id": item.get("content_id", ""),
                        "brand_id": item.get("brand_id", ""),
                        "title": item.get("title") or item.get("content_id", ""),
                        "publications": len(item.get("publications") or []),
                        "visits": int(item.get("visits") or 0),
                        "ai_crawls": int(item.get("ai_crawls") or 0),
                        "geo_cited": int(item.get("geo_cited_count") or 0),
                        "leads": int(item.get("leads") or 0),
                        "revenue_rmb": float(item.get("revenue_rmb") or 0.0),
                    }
                )
            return out
        except Exception:
            return []

    def get_summary(self, brand_id: str = "") -> Dict[str, Any]:
        bf = brand_id.strip() if brand_id and brand_id != "all" else ""
        hub_rows = self._pull_hub_readonly_snapshot(bf)
        merged: Dict[str, Dict[str, Any]] = {}
        if not bf:
            for cid, sig in self.observed_signals.items():
                merged[cid] = dict(sig)
        for row in hub_rows:
            cid = row["content_id"]
            if cid:
                merged[cid] = row
        return {
            "engine_mode": self.engine_mode,
            "risk_tier": "read_only",
            "brand_id": bf,
            "allowed_tools": ALLOWED_READONLY_TOOLS,
            "events_received": len(self.received_events),
            "observed_attribution_signals": list(merged.values()),
            "updated_at": utc_now(),
        }

    def reconcile_content(self, content_id: str, budget_rmb: float = 10000.0) -> Dict[str, Any]:
        obs = self.observed_signals.get(content_id)
        if not obs:
            for row in self._pull_hub_readonly_snapshot():
                if row.get("content_id") == content_id:
                    obs = row
                    break
        if not obs:
            obs = {"content_id": content_id, "publications": 0, "visits": 0, "ai_crawls": 0, "geo_cited": 0, "revenue_rmb": 0.0}
        forecast = self.invoke_readonly_tool(
            "social_roi_evaluate_single",
            {"product_name": content_id, "selling_price_rmb": 199.0, "campaign_budget_rmb": budget_rmb},
        )
        actual_rev = float(obs.get("revenue_rmb") or 0.0)
        actual_roas = round(actual_rev / max(budget_rmb, 1.0), 3)
        return {
            "content_id": content_id,
            "assumed_budget_rmb": budget_rmb,
            "observed": obs,
            "actual_roas": actual_roas,
            "forecast_snapshot": forecast,
            "reconciled_at": utc_now(),
            "contract": "READ_ONLY_WALK_FORWARD_RECONCILE",
        }


def make_handler(app: SocialROIBridgeApp):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, fmt: str, *args: Any) -> None:
            return

        def _send_json(self, code: int, data: Any) -> None:
            raw = json.dumps(data, ensure_ascii=False).encode("utf-8")
            self.send_response(code)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Access-Control-Allow-Origin", "*")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def _read_json(self) -> Dict[str, Any]:
            length = int(self.headers.get("Content-Length") or "0")
            raw = self.rfile.read(length) if length > 0 else b"{}"
            return json.loads(raw.decode("utf-8"))

        def do_OPTIONS(self) -> None:
            self.send_response(HTTPStatus.NO_CONTENT)
            self.send_header("Access-Control-Allow-Origin", "*")
            self.send_header("Access-Control-Allow-Headers", "Content-Type")
            self.send_header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
            self.end_headers()

        def do_GET(self) -> None:
            path = urlparse(self.path).path
            if path == "/health":
                return self._send_json(200, {"status": "ok", "module": "via54-socialroi-pro", "engine_mode": app.engine_mode})
            if path == "/manifest.json":
                return self._send_json(
                    200,
                    {
                        "schema_version": "1.0",
                        "id": "via54-socialroi-pro",
                        "name": "M6 via54SocialROIPro 精算桥接",
                        "description": "严格只读三不做隔离桥接：P10/P50/P90 口袋瀑布、30天回搜溢出、6层All-EO与11天半衰期。",
                        "version": "4.0.0",
                        "category": "attribution_roi",
                        "standalone": True,
                        "risk_tier": "read_only",
                        "ui": {
                            "mount_mode": "subpath_proxy",
                            "base_path": "/m/via54-socialroi-pro/",
                            "nav_items": [{"label": "SocialROIPro 精算", "path": "/", "icon": "trending-up"}],
                            "dashboard_widgets": [{"id": "socialroi_summary", "title": "M6 SocialROIPro 只读精算", "endpoint": "/api/v1/summary", "refresh_sec": 60}],
                        },
                        "mcp": {
                            "transport": "streamable-http",
                            "endpoint": "/mcp",
                            "policy": "read_only_enforced",
                            "allowed_tools": ALLOWED_READONLY_TOOLS,
                        },
                        "events": {
                            "publishes": ["roi.forecast_generated", "geo.refresh_alert"],
                            "subscribes": ["post.published", "site.published", "visit.attributed", "aibot.crawled", "geo.citation_sampled", "deal.converted"],
                            "webhook_path": "/api/v1/events/ingest",
                        },
                    },
                )
            if path == "/api/v1/summary":
                qs = urlparse(self.path).query
                bid = ""
                for part in qs.split("&"):
                    if part.startswith("brand_id="):
                        bid = urllib.parse.unquote(part.split("=", 1)[1]).strip()
                return self._send_json(200, app.get_summary(bid))
            if path == "/api/v1/eval-history":
                runs = list(reversed(app.eval_history[-30:]))
                return self._send_json(200, {"count": len(runs), "runs": runs})
            if path == "/api/v1/mcg/decay":
                qs = urlparse(self.path).query
                days = 30
                for part in qs.split("&"):
                    if part.startswith("days="):
                        try:
                            days = int(part.split("=", 1)[1])
                        except ValueError:
                            pass
                return self._send_json(200, mcg_core.compute_medium_decay_curves(days))
            if path == "/api/v1/mcg/status":
                return self._send_json(200, mcg_core.compute_drift_and_cadence_status())
            if path.startswith("/api/v1/reconcile/"):
                cid = path[len("/api/v1/reconcile/") :].strip("/")
                if cid:
                    return self._send_json(200, app.reconcile_content(cid))
            if path in ("/omni-ui.css", "/omni-charts.js", "/via54-helm.svg", "/favicon.svg", "/favicon.ico"):
                asset = SHARED_DIR / ("via54-helm.svg" if path in ("/via54-helm.svg", "/favicon.svg", "/favicon.ico") else path.lstrip("/"))
                if asset.exists():
                    raw = asset.read_bytes()
                    ct = "text/css; charset=utf-8" if path.endswith(".css") else ("image/svg+xml; charset=utf-8" if asset.suffix == ".svg" else "application/javascript; charset=utf-8")
                    self.send_response(200)
                    self.send_header("Content-Type", ct)
                    self.send_header("Content-Length", str(len(raw)))
                    self.end_headers()
                    self.wfile.write(raw)
                    return
            if path in ("/", "/index.html"):
                raw = (STATIC_DIR / "index.html").read_bytes()
                self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
                return
            self._send_json(404, {"error": "not found"})

        def do_POST(self) -> None:
            path = urlparse(self.path).path
            try:
                body = self._read_json()
            except Exception:
                return self._send_json(400, {"error": "invalid json"})
            if path == "/api/v1/events/ingest":
                return self._send_json(200, app.ingest_event(body))
            if path == "/api/v1/evaluate":
                tool = str(body.get("tool") or "social_roi_evaluate_single")
                args = body.get("arguments") or {}
                try:
                    return self._send_json(200, app.invoke_readonly_tool(tool, args))
                except PermissionError as e:
                    return self._send_json(403, {"error": str(e)})
            if path == "/mcp":
                method = body.get("method")
                req_id = body.get("id")
                if method == "tools/list":
                    tools = [
                        {"name": t, "description": f"Read-only via54SocialROI tool: {t}", "inputSchema": {"type": "object", "properties": {}}}
                        for t in ALLOWED_READONLY_TOOLS
                    ]
                    return self._send_json(200, {"jsonrpc": "2.0", "id": req_id, "result": {"tools": tools}})
                if method == "tools/call":
                    params = body.get("params") or {}
                    tname = str(params.get("name") or "")
                    args = params.get("arguments") or {}
                    try:
                        out = app.invoke_readonly_tool(tname, args)
                        return self._send_json(200, {"jsonrpc": "2.0", "id": req_id, "result": {"content": [{"type": "text", "text": json.dumps(out, ensure_ascii=False)}], "data": out}})
                    except PermissionError as e:
                        return self._send_json(403, {"jsonrpc": "2.0", "id": req_id, "error": {"code": -32003, "message": str(e)}})
            self._send_json(404, {"error": "not found"})

    return Handler


def main() -> None:
    parser = argparse.ArgumentParser(description="M6 via54SocialROIPro Read-Only Bridge")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8106)
    parser.add_argument("--socialroi-dir", default=os.environ.get("VIA54_SOCIALROI_DIR", ""))
    parser.add_argument("--hub-url", default=os.environ.get("VIA54_HUB_URL", ""))
    args = parser.parse_args()

    app = SocialROIBridgeApp(socialroi_dir=args.socialroi_dir, hub_url=args.hub_url)
    class HighConcurrencyHTTPServer(ThreadingHTTPServer):
        request_queue_size = 64
        daemon_threads = True
        allow_reuse_address = True
    srv = HighConcurrencyHTTPServer((args.host, args.port), make_handler(app))
    print(f"[socialroi-bridge] listening on http://{args.host}:{args.port} ({app.engine_mode})", flush=True)
    srv.serve_forever()


if __name__ == "__main__":
    main()
