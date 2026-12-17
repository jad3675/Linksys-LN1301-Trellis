"""Render the web UI screenshots in docs/screenshots from mock API data.

    pip install playwright pillow && playwright install chromium
    python3 tools/screenshots/web.py

It serves internal/web/static itself and answers /api/* from the mock below
(a seven-node house), so no node is needed. Set CHROME to use a system
Chrome instead of Playwright's Chromium.
"""
import asyncio, datetime as dt, functools, http.server, os, pathlib, threading
from PIL import Image
from playwright.async_api import async_playwright

ROOT = pathlib.Path(__file__).resolve().parents[2]
STATIC = ROOT / "internal/web/static"
OUT = ROOT / "docs/screenshots"
TMP = OUT / ".raw"

names=["Main","Upstairs","Office","Basement","DiningRoom","Bedroom","LivingRoom"]
ids={n:("%02x"%i)*16 for i,n in enumerate(names)}
now=dt.datetime.now(dt.timezone.utc); iso=lambda d: d.isoformat()
def nodev(n, ch2, ch5, u2, u5, um, nets2=None, nets5=None, radar=None):
    def rv(role, band, ch, w, u, cl, nets=None, busy=None):
        d={"ifname":"x","role":role,"band":band,"channel":ch,"width":w,"clients":cl,"util":u,"dfs": band=="5g" and 52<=ch<=144,"nets_all":len(nets or []),"nets":nets or [],"busy":busy or [],
           "tx_power": (17 if (band=="2g" and n in ("Upstairs","DiningRoom")) else (24 if band=="5g" else 23)) if role=="ap" else 30, "power_cap": 17 if (band=="2g" and n in ("Upstairs","DiningRoom") and role=="ap") else 0}
        return d
    b2=[{"channel":c,"busy":v} for c,v in [(1,8),(2,6),(3,5),(4,9),(5,12),(6,21),(7,14),(8,6),(9,4),(10,7),(11,31)]]
    b5=[{"channel":c,"busy":v} for c,v in [(36,4),(40,3),(44,1),(48,2),(52,0),(56,0),(60,1),(64,0)]]
    return {"node":ids[n],"name":n,"online":True,"radar":radar or [],"radios":[
        rv("ap","2g",ch2,20,u2,4,nets2,b2), rv("ap","5g",ch5,80,u5,3,nets5,b5), rv("mesh","5g",149,80,um,0)]}
U=lambda b,s_: {"busy":b,"self":s_,"other":round(b-s_,1)}
nets2=[{"bssid":"aa:bb:cc:00:00:%02x"%i,"ssid":s,"channel":c,"width":20,"signal":sg} for i,(s,c,sg) in enumerate([("NETGEAR42",6,-58),("xfinitywifi",11,-63),("DIRECT-roku",11,-71),("",1,-80)])]
nets5=[{"bssid":"aa:bb:cc:00:01:%02x"%i,"ssid":s,"channel":c,"width":80,"signal":sg} for i,(s,c,sg) in enumerate([("NETGEAR42-5G",36,-72),("Spectrum",149,-81)])]
wifi={"settings":{"steer":"","survey_at":"03:30","tz":"America/New_York","auto_apply":False,"scan_backhaul":True},"roaming":True,"mode":"observe",
 "nodes":[nodev("Main",1,48,U(7.9,2.5),U(4,2),U(15.4,8.4),nets2,nets5), nodev("Upstairs",6,36,U(22,4),U(6,3),U(12,6)), nodev("Office",11,48,U(48,6),U(9,4),U(19,7),nets2), nodev("Basement",1,44,U(11,3),U(3,1),U(14,7)),
          nodev("DiningRoom",6,40,U(14,6),U(5,2),U(13,6)), nodev("Bedroom",11,36,U(9,2),U(4,2),U(16,8)), nodev("LivingRoom",1,52,U(12,4),U(7,3),U(18,7),radar=[60])],
 "survey":{"running":False,"done":0,"total":0,"last":iso(now-dt.timedelta(hours=18))},
 "plan":{"at":iso(now),"moves":[
    {"kind":"channel","node":ids["Office"],"node_name":"Office","radio":"radio1","band":"2g","from":11,"to":1,"before":{"networks":2,"strong":1,"busy":31,"shared":1},"after":{"networks":1,"strong":0,"busy":8,"shared":0}},
    {"kind":"power","node":ids["Bedroom"],"node_name":"Bedroom","radio":"radio1","band":"2g","from_power":0,"to_power":17,"max_power":23,"reason":"LivingRoom is close (about -36 dBm on this band), and another node too; the weakest client with no closer node has 9 dB to spare"},
    {"kind":"power","node":ids["Basement"],"node_name":"Basement","radio":"radio1","band":"2g","from_power":17,"to_power":20,"max_power":23,"reason":"a client with no closer node is at -76 dBm"},
    {"kind":"channel","node":ids["Upstairs"],"node_name":"Upstairs","radio":"radio0","band":"5g","from":36,"to":52,"dfs":True,"before":{"networks":0,"strong":0,"busy":4,"shared":2},"after":{"networks":0,"strong":0,"busy":0,"shared":1}}],
    "cost_now":5.1,"cost_plan":3.2,"worth":True,"summary":"2 radios to move; about 37% less interference overall. 2 transmit power changes."},
 "backhaul":{"current":149,"best":149,"worth":False,"nodes":7,"summary":"Channel 149 is fine for the backhaul."},
 "steering":{"asked":0,"moved":0,"stayed":0,"observed":3,"sticky":2,"wont_steer":0},
 "recent":[{"at":iso(now-dt.timedelta(minutes=m)),"mac":mac,"kind":k,"from_node":ids[f],"from_band":fb,"to_node":ids[t],"to_band":tb,"to_bssid":"","signal":sg,"expected":ex,"sent":False,"outcome":"observed","name":nm,"from_name":f,"to_name":t}
   for m,mac,k,f,fb,t,tb,sg,ex,nm in [(4,"b6:00:00:00:00:01","roam","Main","5g","Upstairs","5g",-80,-61,"Pixel-9"),(31,"08:00:00:00:00:04","roam","Main","5g","Office","5g",-74,-63,"living-room-tv"),(70,"2e:00:00:00:00:02","band","Bedroom","2g","Bedroom","5g",-48,-58,"")]],
 "insights":[
   {"level":"warn","title":"Office ↔ LivingRoom: strong signal, poor delivery","detail":"Quality 38% at -66 dBm. A good signal with many lost frames usually means interference near one end; a survey with the backhaul included will show it.","action":"survey"},
   {"level":"warn","title":"Office 2.4 GHz channel is 42% busy with other traffic","detail":"Other networks or interference are using much of the airtime. A survey may find a clearer channel.","action":"survey"},
   {"level":"warn","title":"A better channel layout is available","detail":"2 radios to move; about 37% less interference overall.","action":"plan"},
   {"level":"warn","title":"2 sticky clients","detail":"Holding on to a distant node at weak signal: Pixel-9, living-room-tv. Steering is in observe mode.","action":"clients"},
   {"level":"info","title":"living-room-tv is expensive on the air","detail":"863 ms of airtime per MB, 21× the typical client. Slow, distant clients use airtime everyone else on the radio waits for.","action":"client:08:00:00:00:00:04"},
   {"level":"info","title":"Radar moved LivingRoom off channel 60","detail":"The planner avoids that channel there for a week.","action":"node:"+ids["LivingRoom"]}]}
def nd(n, primary=False): return {"id":ids[n],"name":n,"primary":primary,"self":primary,"online":True,"report":{"firmware":"0.7.0-r1","status":{"clients":[],"uptime":100}},"neighbors":[]}
view={"self":ids["Main"],"adopt_left":0,"pending":[],"staging":False,"cluster":{"name":"Home","version":19,"ssids":[],"nodes":[],"snmp":{},"radios":{},"backhaul":{}},"nodes":[nd(n,n=="Main") for n in names]}
info={"node":ids["Main"],"name":"Main","role":"primary","network":"Home","version":19,"primary":ids["Main"]}
cl=lambda mac,host,node,band,sig,cost,sticky=False,target=None: {"mac":mac,"ifname":"x","ssid":"Home","band":band,"signal":sig,"tx_rate":27,"rx_rate":1,"tx_bytes":1,"rx_bytes":1,"tx_bps":12000,"rx_bps":800,"connected":3000,"inactive":10,"hostname":host,"node":ids[node],"node_name":node,"roams":1,"air_cost":cost,
   "caps":{"btm":True,"beacon":True,"nr":True,"vht":True,"he":host!="living-room-tv","streams":1 if host=="living-room-tv" else 2},"steer":{"sticky":sticky,"target":target,"steerable":True,"asked":1,"moved":0}}
clients={"clients":[cl("b6:00:00:00:00:01","Pixel-9","Main","5g",-80,52,True,{"node":ids["Upstairs"],"band":"5g","bssid":"","signal":-61,"source":"report"}),
  cl("08:00:00:00:00:04","living-room-tv","Main","5g",-74,863,True),cl("8c:00:00:00:00:03","macbook","Main","5g",-47,41),cl("2e:00:00:00:00:02","","Bedroom","2g",-48,38)],"roams":[]}
sig=[{"at":iso(now-dt.timedelta(minutes=120-i)),"node":ids["Main"] if i<80 else ids["Upstairs"],"band":"5g","signal":(-79+(i%5)) if i<80 else -60+(i%3)} for i in range(0,120,2)]
detail=dict(clients["clients"][0], steer={"sticky":True,"target":{"node":ids["Upstairs"],"band":"5g","bssid":"","signal":-61,"source":"report"},"steerable":True,"asked":1,"moved":1,
   "attempts":[{"at":iso(now-dt.timedelta(minutes=40)),"mac":"b6:00:00:00:00:01","kind":"roam","from_node":ids["Main"],"from_band":"5g","to_node":ids["Upstairs"],"to_band":"5g","signal":-80,"expected":-61,"sent":True,"outcome":"moved"}],"signals":sig},
   roams_log=[{"at":iso(now-dt.timedelta(minutes=40)),"mac":"b6:00:00:00:00:01","from":ids["Main"],"to":ids["Upstairs"],"from_name":"Main","to_name":"Upstairs"}])
alerts={"events":["node_down","node_up","backhaul_degraded","backhaul_recovered","node_joined","node_removed","primary_changed","upgrade_started","node_upgraded","upgrade_failed","radar_detected","channel_plan_applied","backhaul_channel_changed","survey_done","config_restored"],
 "defaults":["node_down","node_up","backhaul_degraded","primary_changed","upgrade_failed","radar_detected","channel_plan_applied","config_restored"],
 "titles":{"node_down":"Node down","node_up":"Node back up","backhaul_degraded":"Backhaul degraded","backhaul_recovered":"Backhaul recovered","node_joined":"Node joined","node_removed":"Node removed","primary_changed":"Primary changed","upgrade_started":"Firmware rollout started","node_upgraded":"Node upgraded","upgrade_failed":"Firmware upgrade failed","radar_detected":"Radar detected","channel_plan_applied":"Radio changes applied","backhaul_channel_changed":"Backhaul channel changed","survey_done":"Channel survey done","config_restored":"Configuration restored"},
 "targets":[{"id":"a1","name":"Phone","kind":"ntfy","url":"https://ntfy.sh/x","status":{"sent":14,"failed":0,"dropped":0,"last_ok":iso(now-dt.timedelta(hours=3)),"queued":0}},
            {"id":"a2","name":"Homelab Discord","kind":"discord","url":"https://discord.com/api/webhooks/x","events":["node_down","node_up","upgrade_failed"],"status":{"sent":3,"failed":1,"dropped":0,"last_ok":iso(now-dt.timedelta(days=2)),"last_error":"the service answered 404 Not Found","last_fail":iso(now-dt.timedelta(hours=1)),"queued":1}}]}
history={"versions":[
 {"version":27,"at":iso(now-dt.timedelta(hours=4)),"source":"nightly channel plan","changes":["nodes[Office] › channel 2.4 GHz: 11 → 1","nodes[Bedroom] › tx power 2.4 GHz: (none) → 17"]},
 {"version":26,"at":iso(now-dt.timedelta(hours=20)),"source":"admin","changes":["wifi › steer: observe → on","wifi › band steer: (none) → on"]},
 {"version":25,"at":iso(now-dt.timedelta(days=1)),"source":"backhaul suggestion","changes":["backhaul › channel: 149 → 157"]},
 {"version":24,"at":iso(now-dt.timedelta(days=1,hours=2)),"source":"admin","changes":["alerts › targets: added Phone"]},
 {"version":23,"at":iso(now-dt.timedelta(days=2)),"source":"adoption","changes":["nodes: added LivingRoom"]},
 {"version":22,"at":iso(now-dt.timedelta(days=3)),"source":"admin","changes":["ssids[Home] › key: changed","ssids[Home] › bands: [2g, 5g] → [2g]","ssids: added Guest","ssids[Guest] › vlan: (none) → 30","roaming: off → on"]},
 {"version":21,"at":"0001-01-01T00:00:00Z","source":"system","changes":[]}]}
metrics={"start":iso(now-dt.timedelta(hours=1)),"step":10,"series":{"air.2g.busy":[8+(i%7) for i in range(360)],"air.5g.busy":[4+(i%3) for i in range(360)],"air.mesh.busy":[15+(i%9) for i in range(360)],"air.2g.other":[5+(i%4) for i in range(360)],"air.5g.other":[2]*360,"air.mesh.other":[7+(i%5) for i in range(360)]}}


def serve():
    h = functools.partial(http.server.SimpleHTTPRequestHandler, directory=str(STATIC))
    http.server.SimpleHTTPRequestHandler.log_message = lambda *a: None
    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), h)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return f"http://127.0.0.1:{srv.server_address[1]}"

async def run(base, shot, action, width=1180, dark=False):
    async with async_playwright() as p:
        kw = {"executable_path": os.environ["CHROME"]} if os.environ.get("CHROME") else {}
        b = await p.chromium.launch(**kw)
        pg = await b.new_page(viewport={"width": width, "height": 1000}, color_scheme="dark" if dark else "light")
        errs = []
        pg.on("pageerror", lambda e: errs.append(str(e)))
        async def route(r):
            path = r.request.url.split("://", 1)[1].split("/", 1)[1]
            for pre, val in [("api/alerts", alerts), ("api/history", history), ("api/info", info), ("api/view", view), ("api/wifi", wifi), ("api/clients/", detail), ("api/clients", clients),
                             ("api/metrics", metrics), ("api/events", {"events": [{"at": iso(now), "kind": "survey_done", "detail": "2 radios to move"}]})]:
                if path.startswith(pre):
                    return await r.fulfill(json=val)
            if path.startswith("api/"):
                return await r.fulfill(json={})
            return await r.continue_()
        await pg.route(base + "/**", route)
        await pg.goto(base + "/")
        await pg.wait_for_timeout(1200)
        await action(pg)
        await pg.screenshot(path=str(TMP / shot), full_page=True)
        await b.close()
        if errs:
            raise SystemExit(f"{shot}: page errors: {errs}")

async def radio(pg):
    await pg.click("button[data-tab=radio]"); await pg.wait_for_timeout(700)
    await pg.click("text=Show survey >> nth=0"); await pg.wait_for_timeout(300)
async def client(pg):
    await pg.click("button[data-tab=clients]"); await pg.wait_for_timeout(700)
    await pg.click("text=Pixel-9"); await pg.wait_for_timeout(700)
async def graphs(pg):
    await pg.click("button[data-tab=graphs]"); await pg.wait_for_timeout(900)
async def overview(pg):
    await pg.wait_for_timeout(300)
async def alertstab(pg):
    await pg.click("button[data-tab=alerts]"); await pg.wait_for_timeout(700)
async def alertedit(pg):
    await pg.click("button[data-tab=alerts]"); await pg.wait_for_timeout(700)
    await pg.click("text=Edit >> nth=0"); await pg.wait_for_timeout(400)
async def settings(pg):
    await pg.click("button[data-tab=settings]"); await pg.wait_for_timeout(900)

def save(raw, name, box=None, width=None):
    im = Image.open(TMP / raw).convert("RGB")
    if box:
        im = im.crop(tuple(min(v, lim) for v, lim in zip(box, (im.size[0], im.size[1], im.size[0], im.size[1]))))
    if width and im.size[0] > width:
        im = im.resize((width, int(im.size[1] * width / im.size[0])), Image.LANCZOS)
    im.save(OUT / name, optimize=True)
    print(name, im.size)

def main():
    TMP.mkdir(parents=True, exist_ok=True)
    base = serve()
    for shot, act, w, dark in [("radio.png", radio, 1180, False), ("client.png", client, 1180, False), ("graphs.png", graphs, 1180, False),
                               ("overview.png", overview, 1180, False), ("radio-dark.png", radio, 420, True),
                               ("alerts.png", alertstab, 1180, False), ("alertedit.png", alertedit, 1180, False), ("settings.png", settings, 1180, False)]:
        asyncio.run(run(base, shot, act, w, dark))
    h = Image.open(TMP / "radio.png").size[1]
    save("radio.png", "web-radios.png", (0, 0, 1180, 2050))
    save("radio.png", "web-radios-steering.png", (0, max(0, h - 1550), 1180, h))
    save("client.png", "web-client.png", (0, 60, 1180, 760))
    save("graphs.png", "web-airtime.png")
    save("overview.png", "web-overview-insights.png", (0, 0, 1180, 505))
    save("radio-dark.png", "web-radios-phone-dark.png", (0, 0, 10000, 2600), width=420)
    save("alerts.png", "web-alerts.png", (0, 0, 1180, 760))
    save("alertedit.png", "web-alert-edit.png", (0, 0, 1180, 900))
    hs = Image.open(TMP / "settings.png").size[1]
    save("settings.png", "web-history.png", (0, max(0, hs - 760), 1180, hs))
    for f in TMP.iterdir():
        f.unlink()
    TMP.rmdir()

if __name__ == "__main__":
    main()
