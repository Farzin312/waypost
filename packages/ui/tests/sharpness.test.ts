import fs from "node:fs";
import http from "node:http";
import type { AddressInfo } from "node:net";
import path from "node:path";
import sharp from "sharp";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { parseContract, parseScreen } from "../src/core/contract.js";
import { drawnSize, pictureName } from "../src/runtime/sharpness.js";
import { assertWaypostReport, commitAll, initGit, makeRepo, runCli, runCliAsync, type ReportJson } from "./helpers.js";

/** A real 160×90 film. */
const FILM = Buffer.from("GkXfo59ChoEBQveBAULygQRC84EIQoKEd2VibUKHgQJChYECGFOAZwEAAAAAAAnTEU2bdLpNu4tTq4QVSalmU6yBoU27i1OrhBZUrmtTrIHYTbuMU6uEElTDZ1OsggE0TbuMU6uEHFO7a1Osggm97AEAAAAAAABZAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAVSalmsirXsYMPQkBNgI1MYXZmNjMuMTYuMTAwV0GNTGF2ZjYzLjE2LjEwMESJiECPQAAAAAAAFlSua9euAQAAAAAAAE7XgQFzxYjhADkrZhgFWJyBACK1nIN1bmSIgQCGhVZfVlA4g4EBI+ODhDuaygDgkLCBoLqBWpqBAlWwhFW5gQFV7oEA7AEAAAAAAAACAAASVMNn/HNzoGPAgGfImkWjh0VOQ09ERVJEh41MYXZmNjMuMTYuMTAwc3PWY8CLY8WI4QA5K2YYBVhnyKFFo4dFTkNPREVSRIeUTGF2YzYzLjI0LjEwMCBsaWJ2cHhnyKFFo4hEVVJBVElPTkSHkzAwOjAwOjAxLjAwMDAwMDAwMAAfQ7Z1SALngQCjR/yBAACAsCoAnQEqoABaAALHCIWFiJmEiAgCGKAjx2IP8z/GDmzIdch/FP9yP7X8hNHfoX3I/cD+wbpKwHzrvGvyL/Ffjn/aP/h8Zv8r7AftA9wH9O/7J/SP2D/ufcB8wP8Z/nX+W/sXvp+gH/jeoD/Rv6x6vP8b+//6AfQB/SX0hv+j/ePgC/Zr/r/574Ev1b++TRIP4x5aPEz8rqgPdeY7/cPNT/K7oH+xfwH6AeODyHuKf7T2QRgPi5fzPWAf5/+5/1X/Rf5T2C/RPsA/qv/wf6H+IHygdQd+pefmH82sQm3bEMrnixSDP9NPqqzNjE/UKWv92kmbKklb+kAWHM0E0kzv7kn3VMLCdmGBM06FWkq/YLgEBrc8GhuK133W7h6MFFPor7AYRohK4J+84AS2SZvS8MQc/dubIMn3yQbuw0e4pGKf6+Pxck++gQHE6388FOnFMCqiADI3D8TjwNE3rMoA/v206VaMB4Q0Zs39QdtDw6qaE7SMgZnjzgFtOzC/syi78TZb/8LIfNeKjftxY18lo+4rk2n0tGu6W4kyF4NkfejFxHfEXKTptsWKa8GSIz0a0NFpsIIQRKXZSAL8k4wtN85MxAc7wiyONExO9W9AFY2SkN2hlAwCtQAVcyXKKrVn4TLcuWkuUTnFf/4CJsQnN9+LTkJ2DPr67rgJW5z2g6UhyqPC+JE6wkoHLsauc03EwMqOehhy0hEQo1sf6yaR2unpphn7O+2eajvWU07sIoCUgfXsM1569fr3iMihK7L1TVcSJ4OYOfAhKP1pFmjK0jIR0sc/9ltCtXDEs4fuCoc9sin84gm9AGw1B33EB/+4evOYt8fm0uvmE6mZpQ8d00VhiPbafEHtbbcT7RgAAfacRlu6lhW6sm2nF5AF1/3zComQNplReiggS6aWJb4uL8ryKu5H/7yIsKBmZG0/9H1XlbIP71ToOujy2uu62oVxBYKtzpmgRl9A1e0sfKazMEVlEodCvwiR3AygAAAAcfG/AADMuW3Kc8N6eeLx6ZKU5iL5Cdu0xifLC9rbQ9KafASYvVHjEAobga4exw++BCe5flXxgl6/uFtEHoHpw+iJhxH7LApZn5E1l6HcqgnPzhQP2pbA5cn4T9tW9ltSuwy2ZzP770WVTI1jMu1IAADBhUAID0AIheUANKx0J/r/BIf1Od2jcowgl/xcv4sBn5qzgusyAPiBehnwzT/fuiaVPcy6L/6WAz81ZwXWZALBAUDceKrjH3/O7ZxdYs5cQsrZw1H1T/59IAABWR31cUlyp9XjH3s2QfgC30DeMuowuIwA7CwqiAJT3HbvCCxR+H6/otAPprlD//HG7A6q2NSjk6WX1K1XnYTL8Nf/44L1e5fRj+LrScF3kgPVlh6agdjYyNDaFojAcZez6RkYov+VMmyJpLRfWYrNjdVy9dsAAGLrshv0ScianqyJNT1ZETiMoAA561PBaCemQAHCivutsLIpzF4M+wsB0VW3oT/kVbrDtN0qn4odYNfKIBxdNSaQqdRV3d9rGcgnOuH6RuRLF6mCNVxjUq1NHAZgIJHGJ1bKGch+814ILC8vB+MCZAfJCv10yBMgeMNDp09F3Q31KEyKh5NOnbr2pqrjMGW6/S8RhtEZWy3koNRMWyUPychkNVHncgcfEM5fpMTbDnjYABggnKt34jrKSNL4EgoQKxHZWkJRB/Oqut8kjKtGiFcvnWH1ehrEQtrMa4ZfZHPGwOd7vMOyDA8AAUlhlSZuBQ6VnWWaIWwoxjKNkut0I0oSPs5y203Q///uPrhclrSZ1QuXDCAU/8f23sOlhGGYFG4bioGegMCFANbODB1mDhRy8NQ//GFmJkaMSNUU3twaYHAVtzCN7eyASG2SOKYr7rbAGwB6AJSHixYChgfpG5L/0RzCC0k7zxE65i7/x+upeYoKE7bXIB4oYN31EP3F9zAgprTSX0+EijrJa4ZH4hjRrNGZYK+62wsFUlAocBiWABaCESFkX7X6LnCtZRzFBSOYQ6AM8xAmVypOkOEsgKOzg24USmTcpQuY/DRBkxL+hbxxpalO23fBhuomlICho0Sf92wULvhC2iSMEoN3TkRgAb1CM6kiQAlNydw2RVv8Xw4CwqeDZf/rMu8c9hh9xF9HQJ5XJPE6Sj+Q31du+UwAAZCXX1SyTne7zBRe143NEgfqyX6TIbQESIqaUiwOoWd51vuQQsYjR06YzPXsmgtI+32ORpzyhbhauMRYbT4SzG6b4jjgAeN2lxEeFeJS1D7UhctpF3I6KQ4qeEZYJhL8iyO0AASEQzAAKi9N/9q8h6wfm0+AKGeawLiE8Oukb5Vep7XmLKiErqqPUNVv1W9l5Xy0y1QS3L7WjhP6gQCNuweV7d4sLLh3RZ9Z+Gl+Gm+WMrgua9hVZ5Dt0cbmdaKYODurfLXQopMq+AklprtjsRZrW2/X6Xj/JS4YDUAII3CdYFDBG6WQUMEbnBhZgmf91UWXRVX3QAAAAPQXh//98uLEwNzEFP48qHKnxuJ/TGfoado5ALQj7ANjnSmLCrH4lHJS1wcRaaMKLBJNBYgAsIJ2Gz+UJy88dSX+pXgp2s/1A+UvWbQ1Gd5f60djs2vTd2Tb582kgWA7cLC4EaUiGbF77/qt3sWLFBxapy0PCQu23/z5oGAgcwG//ZRokKDTr3xNp/L1iZQsSbdMC/xfJV0uK81xYndiddJ4TgdAAegvAABUCAAAHFO7a5G7j7OBALeK94EB8YIBtfCBAw==", "base64");
const SVG = '<svg xmlns="http://www.w3.org/2000/svg" width="20" height="10"><rect width="20" height="10"/></svg>';

const page = (body: string, css = "") =>
  `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>t</title>` +
  `<style>body{margin:0}img,video,canvas{display:block}${css}</style></head><body><main><h1>Pictures</h1>${body}</main></body></html>`;

/** Each page holds seeded defects and, where it matters, the healthy twin that must stay quiet. */
const PAGES: Record<string, string> = {
  "/files": page(
    `<img class="small" src="/px/300x200/small.png" width="300" height="200" alt="">
     <img class="fine" src="/px/600x400/fine.png" width="300" height="200" alt="">
     <div style="height:4000px"></div>
     <img class="lazy" loading="lazy" src="/px/200x100/lazy.png" width="320" height="160" alt="">`,
  ),
  "/sizes": page(
    `<img class="wrong" src="/px/1200x600/wrong.png?w=1200" srcset="/px/320x160/wrong.png?w=320 320w, /px/1200x600/wrong.png?w=1200 1200w" sizes="100px" style="width:360px" alt="">
     <img class="both" src="/px/420x210/both.png?w=420" srcset="/px/160x80/both.png?w=160 160w, /px/420x210/both.png?w=420 420w" sizes="40px" style="width:360px" alt="">
     <img class="right" src="/px/1200x600/right.png?w=1200" srcset="/px/320x160/right.png?w=320 320w, /px/1200x600/right.png?w=1200 1200w" sizes="360px" style="width:360px" alt="">
     <picture><source srcset="/px/200x100/art.png 1x, /px/800x400/art.png 2x"><img class="dense" src="/px/200x100/art.png" width="200" height="100" alt=""></picture>`,
  ),
  "/styles": page(
    `<div class="box cover"></div><div class="box sized"></div><div class="box tile"></div><div class="box set"></div><div class="box fine"></div>`,
    `.box{width:320px;height:200px}
     .cover{background:url(/px/400x100/cover.png) center/cover}
     .sized{background:linear-gradient(#0000,#0000),url("/px/300x300/sized.png") 0 0/100% auto no-repeat}
     .tile{background:url(/px/64x64/tile.png)}
     .set{background-image:image-set(url(/px/320x200/set1.png) 1x,url(/px/640x400/set2.png) 2x);background-size:cover}
     .fine{background:url(/px/800x500/finebg.png) center/cover}`,
  ),
  "/drawn": page(
    `<canvas id="flat" width="300" height="150"></canvas><canvas id="dense" width="600" height="300" style="width:300px;height:150px"></canvas>
     <video class="film" src="/film.webm" width="320" height="180" muted></video><video class="tiny" src="/film.webm?small" width="80" height="45" muted></video>
     <video class="broken" src="/missing.webm" width="320" height="180" poster="/px/320x180/poster.png"></video>`,
  ),
  "/scene": page(
    `<div class="stage"><div class="world"><img class="hero" src="/px/640x400/hero.png" width="320" height="200" alt=""></div></div>
     <div class="turned"><img class="spun" src="/px/640x400/spun.png" width="320" height="200" alt=""></div>
     <div style="height:3000px"></div>
     <script>addEventListener("scroll",()=>{document.querySelector(".world").style.transform="scale("+(1+Math.min(1,scrollY/1000))+")"})</script>`,
    `.stage{position:sticky;top:0;height:210px;overflow:hidden}.world{transform-origin:0 0}.turned{rotate:45deg;width:320px}`,
  ),
  // Five galleries on one screen. Each picks a softer picture every time somebody starts it from the beginning again.
  "/shelves": page(
    [1, 2, 3, 4, 5].map((n) => `<div class="shelf" id="s${n}"><img src="/px/200x100/shelf${n}.png" width="200" height="100" alt=""><i></i></div>`).join("") +
      `<script>const real=Element.prototype.scrollTo,starts={};Element.prototype.scrollTo=function(...a){if(this.className==="shelf"&&a[0]?.left===-1e7){const n=starts[this.id]=(starts[this.id]??0)+1;if(n>1)this.firstChild.src="/px/80x40/"+this.id+"-again"+n+".png"}return real.apply(this,a)}</script>`,
    `.shelf{width:300px;height:110px;overflow-x:auto;display:flex}.shelf img{flex:none}.shelf i{flex:none;width:900px}`,
  ),
  "/panel": page(
    `<div class="panel"><div style="height:3000px"></div><img class="deep" loading="lazy" src="/px/200x100/deep.png" width="320" height="160" alt=""></div>`,
    `.panel{height:80vh;overflow-y:auto}h1{margin:0}`,
  ),
  "/density": page(
    `<img class="dense" src="/px/100x100/one.png" srcset="/px/100x100/one.png 1x, /px/500x500/two.png 2x" width="300" height="300" alt="">
     <picture><source media="(min-width: 9000px)" srcset="/px/100x100/shared.png 100w, /px/900x900/never.png 900w" sizes="50px"><img class="plain" src="/px/100x100/shared.png" width="300" height="300" alt=""></picture>
     <picture><source srcset="/px/150x150/first.png"><img class="a" src="/px/900x900/fallback.png" width="300" height="300" alt=""></picture>
     <picture><source srcset="/px/120x120/second.png"><img class="b" src="/px/900x900/fallback.png" width="300" height="300" alt=""></picture>
     <img class="tall" src="/px/100x100/tall.png" width="100" height="300" alt="">`,
  ),
  "/late": page(
    `<div style="height:3000px"></div><img class="slow" loading="lazy" src="/slow/100x100/slow.png" width="300" height="300" alt="">
     <img class="gone" src="/missing.png" width="300" height="300" alt=""><img class="stuck" src="/stall/stuck.png" width="300" height="300" alt="">`,
  ),
  "/calc": page(
    `<div class="box soft"></div><div class="box sharp"></div><div class="box odd"></div>`,
    `.box{width:300px;height:200px;background-repeat:no-repeat}
     .soft{background-image:url(/px/100x100/calc.png);background-size:calc(100% - 10px) auto}
     .sharp{background-image:url(/px/600x600/calcfine.png);background-size:calc(50% + 100px) auto}
     .odd{background-image:url(/px/100x100/odd.png);background-size:min(80%, 250px) auto}`,
  ),
  "/scheme": page(
    `<picture><source media="(prefers-color-scheme: dark)" srcset="/px/100x100/night.png"><img src="/px/600x600/day.png" width="300" height="300" alt=""></picture>`,
  ),
  "/aside": page(
    `<div class="row"><img class="near" src="/px/600x600/near.png" width="300" height="300" alt=""><img class="far" loading="lazy" src="/px/100x100/far.png" width="300" height="300" alt=""></div>
     <div class="host"></div><script>document.querySelector(".host").attachShadow({mode:"open"}).innerHTML='<div style="width:300px;overflow-x:auto"><img loading="lazy" src="/px/100x100/inner.png" width="300" height="300" style="display:block;margin-left:9000px" alt=""></div>'</script>`,
    `.row{display:flex;width:400px;overflow-x:auto}.row img{flex:none}.far{margin-left:12000px}`,
  ),
  "/shadow": page(
    `<div class="omit"></div><div class="map"></div><script>for (const [host, file] of [["omit", "100x100/omitted"], ["map", "600x600/mapped"]]) document.querySelector("." + host).attachShadow({mode:"open"}).innerHTML='<img src="/px/' + file + '.png" width="300" height="300" style="display:block" alt="">'</script>`,
  ),
  "/boxes": page(
    `<div class="spin"><img class="big" src="/px/100x100/spinzoom.png" width="100" height="100" alt=""></div>
     <div class="frame"><img class="out" src="/px/100x100/outside.png" width="300" height="300" alt=""></div>
     <div class="loose"><img class="free" src="/px/100x100/escaped.png" width="300" height="300" alt=""></div>`,
    `.spin{padding:80px}.big{zoom:2;transform:rotate(15deg)}.frame{position:relative;width:200px;height:200px;overflow:hidden}.out{position:absolute;left:400px}
     .loose{width:200px;height:200px;overflow:hidden}.free{position:absolute;left:500px}`,
  ),
  // Its pictures exist only while they are in view, as in a virtual list.
  "/virtual": page(
    `<div class="row"><div class="track"></div></div>
     <div class="row back" dir="rtl"><div class="track"></div></div>
     <div class="panel"><div style="height:900px"></div><div class="row deep"><div class="track"></div></div><div style="height:300px"></div></div>
     <pre class="row"><span style="display:block;width:9000px">no pictures here</span></pre>
     <script>for (const row of document.querySelectorAll("div.row")) {
       const draw = () => { const n = Math.floor((Math.abs(row.scrollLeft) + 150) / 300);
         row.firstElementChild.innerHTML = '<img src="/px/' + (n === 2 ? "100x100" : "900x900") + "/" + (row.classList[1] || "plain") + n + '.png" width="300" height="200" style="position:absolute;inset-inline-start:' + n * 300 + 'px" alt="">'; };
       row.addEventListener("scroll", draw); draw(); }</script>`,
    `.row{width:300px;height:200px;overflow-x:auto;margin:0}.track{position:relative;width:3000px;height:180px}.panel{height:300px;width:400px;overflow-y:auto}`,
  ),
  "/arrive": page(
    `<img class="fade" src="/px/100x100/faded.png" width="300" height="300" alt=""><img class="given" width="300" height="300" alt=""><img src="/missing.png?unsized" alt="">
     <img class="swap" src="/px/20x20/standin.png" width="300" height="300" alt=""><div style="opacity:0"><img src="/px/20x10/never.png" width="320" height="160" alt=""></div>
     <script>setTimeout(() => { document.querySelector(".fade").style.opacity = 1; document.querySelector(".given").src = "/px/100x100/given.png"; document.querySelector(".swap").src = "/px/900x900/real.png"; }, 900)</script>`,
    `.fade{opacity:0;transition:opacity .4s}`,
  ),
  "/formats": page(
    `<picture><source type="image/jxl" srcset="/px/100x100/plain.png 100w, /px/900x900/plain.png 900w" sizes="50px"><img src="/px/100x100/plain.png" width="300" height="300" alt=""></picture>
     <div class="typed"></div><canvas class="chart" width="300" height="150"></canvas><canvas class="chart" width="150" height="75" style="width:300px;height:150px"></canvas>
     <img class="hero bg-[url(https://cdn.test/a.png?sig=SECRET)] SECRET/path" src="/px/100x100/signed.png" width="300" height="300" alt=""><img class="glyph" src="/px/20x20/glyph.png" width="20" height="20" alt="">`,
    `.typed{width:300px;height:300px;background-image:image-set(url(/px/900x900/new.jxl) 1x type("image/jxl"),url(/px/100x100/old.png) 1x type("image/png"));background-size:cover}`,
  ),
  "/endless": page(`<div class="more"></div><script>addEventListener("scroll",()=>{document.querySelector(".more").style.height=scrollY+4000+"px"});document.querySelector(".more").style.height="4000px"</script>`),
  "/quiet": page(
    `<img src="/pic.svg" width="320" height="160" alt=""><img src="/vector" width="320" height="160" alt="">
     <img src="/px/16x16/icon.png" width="24" height="24" alt=""><img src="/px/1x90/strip.png" width="320" height="90" alt="">
     <img src="/px/32x32/sprite.png" width="320" height="320" style="image-rendering:pixelated" alt="">
     <img src="/px/20x10/blurred.png" width="320" height="160" style="filter:blur(12px)" alt="">
     <div style="opacity:0"><img src="/px/20x10/hidden.png" width="320" height="160" alt=""></div>
     <img src="data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==" width="320" height="160" alt="">`,
  ),
};

let server: http.Server;
let baseUrl = "";

beforeAll(async () => {
  server = http.createServer(async (req, res) => {
    const url = new URL(req.url ?? "/", "http://x");
    const size = /^\/px\/(\d+)x(\d+)\//.exec(url.pathname);
    if (PAGES[url.pathname]) res.writeHead(200, { "content-type": "text/html; charset=utf-8" }).end(PAGES[url.pathname]);
    else if (size) res.writeHead(200, { "content-type": "image/png" }).end(await sharp({ create: { width: Number(size[1]), height: Number(size[2]), channels: 3, background: "#456" } }).png().toBuffer());
    else if (/^\/slow\//.test(url.pathname)) setTimeout(async () => res.writeHead(200, { "content-type": "image/png" }).end(await sharp({ create: { width: 100, height: 100, channels: 3, background: "#456" } }).png().toBuffer()), 1_500);
    else if (url.pathname.startsWith("/stall/")) res.writeHead(200, { "content-type": "image/png" }).flushHeaders();
    else if (url.pathname === "/narrow") res.writeHead(200, { "content-type": "text/html; charset=utf-8" }).end(page(`<p>x</p><script>if (innerWidth > 1500) location.href = "/quiet"</script>`));
    else if (url.pathname === "/mixed") res.writeHead(200, { "content-type": "text/html; charset=utf-8" }).end(page(`<p>x</p><script>location.href = innerWidth > 1500 ? "/files" : "/quiet"</script>`));
    else if (url.pathname === "/inline") {
      const data = async (px: number) => `data:image/png;base64,${(await sharp({ create: { width: px, height: px, channels: 3, background: "#456" } }).png().toBuffer()).toString("base64")}`;
      const body = page(`<img class="written" src="${await data(100)}" width="300" height="300" alt=""><img src="${await data(32)}" width="300" height="300" alt="">`);
      res.writeHead(200, { "content-type": "text/html; charset=utf-8" }).end(body);
    } else if (url.pathname === "/film.webm") res.writeHead(200, { "content-type": "video/webm", "content-length": FILM.length }).end(FILM);
    else if (url.pathname === "/pic.svg" || url.pathname === "/vector") res.writeHead(200, { "content-type": "image/svg+xml" }).end(SVG);
    else if (url.pathname === "/moved") res.writeHead(302, { location: "/quiet" }).end();
    else res.writeHead(404, { "content-type": "text/plain" }).end("not found");
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  baseUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});

afterAll(() => new Promise<void>((resolve) => server.close(() => resolve())));

const CONTRACT = 'schema_version: "1"\nframework: html\n';

async function measure(routes: string, args: string[] = [], contract = CONTRACT): Promise<{ status: number; report: ReportJson; stderr: string; dir: string }> {
  const dir = makeRepo({ "ui/contract.v1.yaml": contract });
  const res = await runCliAsync(["probe", "--dir", dir, "--url", baseUrl, "--routes", routes, "--only", "sharpness", "--format", "json", ...args]);
  return { status: res.status, report: assertWaypostReport(JSON.parse(res.stdout) as ReportJson), stderr: res.stderr, dir };
}
const lines = (r: ReportJson) => r.findings.map((f) => `${f.code}: ${f.message}`);

// Each case mostly waits for its own browser.
describe.concurrent("waypost-ui probe: picture sharpness (real Chromium)", () => {
  it("reports each soft picture once, at its worst screen, and leaves sharp ones alone", async () => {
    const { status, report, stderr, dir } = await measure("/files,/sizes");
    expect(status).toBe(0); // advice by default; `rules` can make it an error
    expect(report.findings.every((f) => f.severity === "warning" && f.path === "ui/contract.v1.yaml")).toBe(true);
    const text = lines(report).join("\n");
    for (const quiet of ["fine.png", "right.png", "art.png"]) expect(text).not.toContain(quiet);
    expect(report.findings).toHaveLength(4);
    expect(text).toMatch(/lazy\.png \(img\.lazy\) is clearly blurry: stretched 3\.20x at 1728x1117@2, scrolled to \d{4}px\. It has 200×100 pixels and needs 640×320\. Export it 640px wide/);
    expect(text).toMatch(/small\.png \(img\.small\) is clearly blurry: stretched 2\.00x at 1728x1117@2\. It has 300×200 pixels and needs 600×400\./);
    expect(text).toMatch(/^sharpness_sizes: .*wrong\.png .*The browser picked 320px although srcset offers 1200px, so correct sizes="100px"\.$/m);
    expect(text).toMatch(/^sharpness_sizes: .*both\.png .*picked 160px although srcset offers 420px, so correct sizes="40px" and export it 720px wide\.$/m);
    expect(stderr).toContain("/files: 3 picture(s) measured");
    expect(fs.existsSync(path.join(dir, ".waypost-ui"))).toBe(false); // no captures in a quick run
  });

  it("measures backgrounds, canvases and films as they are drawn", async () => {
    const { report } = await measure("/styles,/drawn");
    const text = lines(report).join("\n");
    // 400×100 covering 320×200 is drawn 800 wide; `100% auto` draws 320×320.
    expect(text).toMatch(/Background \/px\/400x100\/cover\.png \(div\.box\.cover\) is clearly blurry: stretched 4\.00x/);
    expect(text).toMatch(/Background \/px\/300x300\/sized\.png .* stretched 2\.13x/);
    expect(text).toMatch(/^sharpness_canvas: .*Canvas canvas#flat is clearly blurry: stretched 2\.00x .*× devicePixelRatio\.$/m);
    expect(text).toMatch(/^sharpness_video: .*Film \/film\.webm \(video\.film\) is clearly blurry: stretched 4\.00x .*Encode it 640px wide/m);
    expect(text).toMatch(/^sharpness_image: .*Poster \/px\/320x180\/poster\.png \(video\.broken\)/m);
    expect(text).toMatch(/^sharpness_unmeasured: .*Could not read the size of \/missing\.webm/m);
    for (const quiet of ["tile.png", "set1.png", "set2.png", "finebg.png", "canvas#dense", "video.tiny"]) expect(text).not.toContain(quiet);
    expect(report.findings).toHaveLength(6);
  });

  it("follows a scene that grows while scrolling, a turned picture and an inner scrolling panel", async () => {
    const { report } = await measure("/scene,/panel");
    const text = lines(report).join("\n");
    expect(text).toMatch(/hero\.png \(img\.hero\) is clearly blurry: stretched 2\.00x at 1728x1117@2, scrolled to \d+px/);
    expect(text).toMatch(/deep\.png \(img\.deep\) is clearly blurry: stretched 3\.20x/);
    expect(text).not.toContain("spun.png"); // its bounding box is larger, its pixels are not
    expect(report.findings).toHaveLength(2);
  });

  it("blames the right thing when srcset lists densities, and keeps both axes and both pictures apart", async () => {
    const { report } = await measure("/density", ["--screens", "1280x800@1"]);
    const text = lines(report).join("\n");
    expect(text).toMatch(/^sharpness_image: .*one\.png \(img\.dense\) .* stretched 3\.00x .*srcset keeps its 500px file for denser screens, so list the files by width \(500w\) with sizes\.$/m);
    expect(text).toMatch(/^sharpness_image: .*shared\.png \(img\.plain\) .*Export it 300px wide/m);
    expect(text).not.toContain("50px\"");
    expect(text).toMatch(/first\.png \(img\.a\) is clearly blurry: stretched 2\.00x/);
    expect(text).toMatch(/second\.png \(img\.b\) is clearly blurry: stretched 2\.50x/);
    expect(text).toMatch(/tall\.png .* stretched 3\.00x .* needs 100×300\. Export it 300px wide/);
    expect(report.findings).toHaveLength(5);
  });

  it("waits for slow pictures and says which ones it could not measure", async () => {
    const { report, stderr } = await measure("/late", ["--screens", "1280x800@1"]);
    const text = lines(report).join("\n");
    expect(text).toMatch(/slow\.png \(img\.slow\) is clearly blurry: stretched 3\.00x/);
    expect(text).toMatch(/^sharpness_unmeasured: .*Could not read the size of (\/missing\.png, \/stall\/stuck\.png|\/stall\/stuck\.png, \/missing\.png) /m);
    expect(report.findings).toHaveLength(2);
    expect(stderr).toContain("/late: 1 picture(s) measured");
  });

  it("works out calculated background sizes, or says it cannot", async () => {
    const { report } = await measure("/calc", ["--screens", "1280x800@1"]);
    const text = lines(report).join("\n");
    expect(text).toMatch(/calc\.png .* stretched 2\.90x/);
    expect(text).toMatch(/^sharpness_unmeasured: .*odd\.png/m);
    expect(report.findings).toHaveLength(2);
  });

  it("opens every color scheme that was asked for", async () => {
    for (const order of ["light,dark", "dark,light"]) {
      const { report } = await measure("/scheme", ["--screens", "1280x800@1", "--color-schemes", order]);
      expect(lines(report)).toEqual([expect.stringMatching(/night\.png .* stretched 3\.00x at 1280x800@1 dark\./)]);
    }
    expect((await measure("/scheme", ["--screens", "1280x800@1", "--color-schemes", "light"])).report.findings).toEqual([]);
  });

  it("goes along galleries that scroll sideways, also in a shadow root", async () => {
    const text = lines((await measure("/aside", ["--screens", "1280x800@1"])).report).join("\n");
    expect(text).toMatch(/far\.png \(img\.far\) .* stretched 3\.00x/);
    expect(text).toMatch(/inner\.png .* stretched 3\.00x/);
    expect(text).not.toContain("near.png");
  });

  it("goes along each gallery once when several are on the screen together", async () => {
    const { report, stderr } = await measure("/shelves", ["--screens", "1280x800@1"]);
    expect(lines(report)).toEqual([]);
    expect(stderr).toMatch(/: 5 picture\(s\) measured/);
  });

  it("applies selectors through a shadow host and refuses ones that mean nothing", async () => {
    const contract = (ignore: string) => `${CONTRACT}probe: { sharpness: { screens: ["1280x800@1"], ignore: ["${ignore}"], zoom: [{ selector: ".map", factor: 3 }] } }\n`;
    const { report } = await measure("/shadow", [], contract(".omit"));
    expect(lines(report)).toEqual([expect.stringMatching(/mapped\.png .* stretched 1\.50x at 1280x800@1 when enlarged 3x/)]);
    const bad = await measure("/shadow", [], contract("img[")); // would silently match nothing
    expect(bad.status).toBe(2);
    expect(lines(bad.report)).toEqual([expect.stringContaining('contract_invalid: probe.sharpness: "img[" is not a selector')]);
  });

  it("follows CSS zoom on a turned picture and leaves out what a frame cuts off", async () => {
    const text = lines((await measure("/boxes", ["--screens", "1280x800@1"])).report).join("\n");
    expect(text).toMatch(/spinzoom\.png .* stretched 2\.00x/);
    expect(text).not.toContain("outside.png");
    expect(text).toContain("escaped.png"); // an absolute child is not cut off by a box it is not placed in
  });

  it("takes no step longer than what shows at once: small galleries, right to left, one inside another", async () => {
    const { report, stderr } = await measure("/virtual", ["--screens", "1280x800@1"]);
    const text = lines(report).join("\n");
    for (const soft of ["plain2.png", "back2.png", "deep2.png"]) expect(text).toMatch(new RegExp(`${soft} .* stretched 3\\.00x`));
    expect(report.findings).toHaveLength(3);
    expect(stderr).toMatch(/: 30 picture\(s\) measured/);
  });

  it("waits for a picture that fades in or gets its file later, and names an unsized one that is broken", async () => {
    const { report, stderr } = await measure("/arrive", ["--screens", "1280x800@1"]);
    const text = lines(report).join("\n");
    expect(text).toMatch(/faded\.png \(img\.fade\) .* stretched 3\.00x/);
    expect(text).toMatch(/given\.png \(img\.given\) .* stretched 3\.00x/);
    expect(text).toMatch(/^sharpness_unmeasured: .*Could not read the size of \/missing\.png/m);
    expect(report.findings).toHaveLength(3); // the stand-in was replaced by a sharp file
    expect(stderr).toContain("1 never became visible");
  });

  it("knows which format was shown, tells canvases apart and keeps addresses in class names out of the report", async () => {
    const contract = `${CONTRACT}probe: { sharpness: { screens: ["1280x800@1"], zoom: [{ selector: ".glyph", factor: 4 }] } }\n`;
    const { report } = await measure("/formats", [], contract);
    const text = lines(report).join("\n");
    expect(text).toMatch(/^sharpness_image: .*plain\.png .*Export it 300px wide/m); // not the fault of the sizes of a format nobody saw
    expect(text).toMatch(/Background \/px\/100x100\/old\.png/);
    expect(text).toMatch(/Canvas canvas\.chart \(number 2\) .* stretched 2\.00x/);
    expect(text).toMatch(/signed\.png \(img\.hero\)/);
    expect(text).not.toContain("SECRET");
    expect(text).toMatch(/glyph\.png .* stretched 4\.00x .* when enlarged 4x/); // 20px, but not once it is enlarged
    expect(report.findings).toHaveLength(5);
  });

  it("measures a picture written into the page, unless it only holds the place", async () => {
    const text = lines((await measure("/inline", ["--screens", "1280x800@1"])).report);
    expect(text).toEqual([expect.stringMatching(/Image data: \(img\.written\) .* stretched 3\.00x/)]);
  });

  it("says where it stopped on a page without an end", async () => {
    const { report } = await measure("/endless", ["--screens", "1280x800@1"]);
    expect(lines(report)).toEqual([expect.stringMatching(/^sharpness_unmeasured: .*Stopped the page at \d+ of \d+px/)]);
  }, 60_000);

  it("stays quiet about vectors, icons, pixel art, placeholders and hidden pictures", async () => {
    const { report, status } = await measure("/quiet");
    expect(report.findings).toEqual([]);
    expect(status).toBe(0);
  });

  it("asks for what the product needs: zoom, screens, limits, ignored pictures and severity", async () => {
    const contract = `${CONTRACT}rules: { sharpness_image: error }
probe:
  sharpness:
    screens: ["1280x800@1", "1280x800@1 zoom 200%"]
    zoom: [{ selector: ".fine", factor: 3 }]
    ignore: [.lazy]
`;
    const { report, status } = await measure("/files", [], contract);
    expect(status).toBe(1);
    const text = lines(report).join("\n");
    expect(text).toMatch(/fine\.png .* stretched 3\.00x at 1280x800@1 zoom 200% when enlarged 3x/);
    expect(text).toMatch(/small\.png .* stretched 2\.00x at 1280x800@1 zoom 200%/);
    expect(report.findings).toHaveLength(2);
    expect((await measure("/files", ["--screens", "1280x800@1"])).report.findings.map((f) => f.message.includes("lazy"))).toEqual([true]);
  });

  it("runs with the other audits by default, can be left out, and fails closed", async () => {
    const run = async (args: string[], contract = CONTRACT) => {
      const res = await runCliAsync(["probe", "--dir", makeRepo({ "ui/contract.v1.yaml": contract }), "--url", baseUrl, "--viewports", "1024x768", "--format", "json", ...args]);
      return { status: res.status, codes: (JSON.parse(res.stdout) as ReportJson).findings.map((f) => f.code) };
    };
    const [full, audits, off] = await Promise.all([
      run(["--routes", "/files"]),
      run(["--routes", "/files", "--only", "audits"]),
      run(["--routes", "/files"], `${CONTRACT}probe: { sharpness: off }\n`),
    ]);
    expect(full.codes).toEqual(["sharpness_image", "sharpness_image"]);
    expect(audits.codes).toEqual([]);
    expect(off.codes).toEqual([]);
    expect(await run(["--only", "sharpness"], `${CONTRACT}probe: { sharpness: off }\n`)).toEqual({ status: 2, codes: ["probe_invalid_option"] });
    for (const screens of ["big", ",", "", "000x000@2"]) expect(await run(["--only", "sharpness", "--screens", screens])).toEqual({ status: 2, codes: ["probe_invalid_option"] });
    // Fine at 1024 wide, but every screen the pictures are measured on ends up on another page.
    const narrow = await run(["--routes", "/narrow", "--screens", "1728x1117@2"]);
    expect(narrow.status).toBe(1);
    expect(narrow.codes.sort()).toEqual(["probe_zero_coverage", "route_redirected"]);
    // Another failure than the one the layout audits met is news, the same one is not.
    const mixed = await run(["--routes", "/mixed", "--screens", "1728x1117@2,1024x768@1"]);
    expect(mixed.status).toBe(1);
    expect(mixed.codes.sort()).toEqual(["probe_zero_coverage", "route_redirected", "route_redirected"]);
    const moved = await measure("/moved,/gone");
    expect(moved.status).toBe(1);
    expect(moved.report.findings).toHaveLength(3); // one for each cause, not one for each screen
    expect(new Set(moved.report.findings.map((f) => f.code))).toEqual(new Set(["route_redirected", "probe_http_error", "probe_zero_coverage"]));
  });
});

describe("sharpness settings", () => {
  it("draws files the way CSS does", () => {
    const box: [number, number] = [400, 200];
    const file: [number, number] = [100, 100];
    expect(drawnSize("cover", box, file)).toEqual([400, 400]);
    expect(drawnSize("contain", box, file)).toEqual([200, 200]);
    expect(drawnSize("fill", box, file)).toEqual([400, 200]);
    expect(drawnSize("none", box, file, [50, 50])).toEqual([50, 50]);
    expect(drawnSize("scale-down", box, [800, 800], [800, 800])).toEqual([200, 200]);
    expect(drawnSize("scale-down", box, file, [100, 100])).toEqual([100, 100]);
    expect(drawnSize("bg cover", box, file)).toEqual([400, 400]);
    expect(drawnSize("bg 50% auto", box, file)).toEqual([200, 200]);
    expect(drawnSize("bg auto 50px", box, file)).toEqual([50, 50]);
    expect(drawnSize("bg auto", box, file, undefined, 2)).toEqual([50, 50]);
    expect(drawnSize("bg calc(100% - 10px) auto", box, file)).toEqual([390, 390]);
    expect(drawnSize("bg calc(-20px + 50%) calc(100% + 5px)", box, file)).toEqual([180, 205]);
    expect(drawnSize("bg min(80%, 250px) auto", box, file).every(Number.isFinite)).toBe(false);
  });

  it("names the file a person can replace", () => {
    expect(pictureName("https://a.test/_next/image?url=%2Fart%2Fhero.webp&w=828&q=75")).toBe("/art/hero.webp");
    expect(pictureName("https://a.test/a%20b.png?v=2")).toBe("/a b.png");
    expect(pictureName("blob:https://a.test/123")).toBe("blob:");
    // A signed address never reaches a report.
    expect(pictureName("https://a.test/_next/image?url=https%3A%2F%2Fcdn.test%2Favatar.png%3Fsig%3DSECRET&w=64")).toBe("/avatar.png");
    expect(pictureName("https://cdn.test/a.png?X-Amz-Signature=SECRET#x")).toBe("/a.png");
    expect(pictureName("not a url.png?sig=SECRET")).toBe("not a url.png");
  });

  it("validates screens and settings", () => {
    expect(parseScreen("1728x1117@2 zoom 150%")).toEqual({ width: 1728, height: 1117, density: 2, zoom: 1.5, label: "1728x1117@2 zoom 150%" });
    for (const bad of ["1728x1117", "1728x1117@0", "1728x1117@2 zoom 50%", "wide"]) expect(() => parseScreen(bad)).toThrow(/invalid screen/);
    const c = (sharpness: string) => parseContract(`${CONTRACT}probe:\n  sharpness: ${sharpness}\n`).probe.sharpness;
    expect(parseContract(CONTRACT).probe.sharpness).toMatchObject({ enabled: true, max_stretch: 1.25, max_density: 2, zoom: [], ignore: [] });
    expect(c("off").enabled).toBe(false);
    expect(c("{ max_stretch: 1.5 }")).toMatchObject({ enabled: true, max_stretch: 1.5, max_density: 2 });
    for (const [bad, why] of [
      ["{ max_stretch: 0.5 }", "max_stretch"],
      ["{ screens: [] }", "at least one screen"],
      ["{ screens: [huge] }", "invalid screen"],
      ["{ zoom: [{ selector: img }] }", "factor"],
      ["{ strech: 2 }", 'unknown key "strech"'],
      ["sometimes", "must be off or a mapping"],
    ] as const)
      expect(() => c(bad)).toThrow(why);
  });

  it("keeps a change from quietly lowering the bar", () => {
    const base = `${CONTRACT}probe:\n  sharpness:\n    zoom: [{ selector: ".map", factor: 2 }]\n`;
    const dir = makeRepo({ "ui/contract.v1.yaml": base, "index.html": "<main>x</main>" });
    initGit(dir);
    commitAll(dir, "base");
    const floor = (contract: string) => {
      fs.writeFileSync(path.join(dir, "ui/contract.v1.yaml"), contract);
      const res = runCli(["static", "--dir", dir, "--base-ref", "main", "--format", "json"]);
      return (JSON.parse(res.stdout) as ReportJson).findings.filter((f) => f.code === "policy_floor_budget_loosened").map((f) => f.message);
    };
    expect(floor(base)).toEqual([]);
    expect(floor(`${base}    screens: ["1728x1117@2.0", "2560x1440@1", "390x844@3", "1728x1117@2 zoom 150%"]\n`)).toEqual([]); // the same screens, written another way
    expect(floor(`${CONTRACT}probe: { sharpness: off }\n`)).toEqual([expect.stringContaining("was switched off")]);
    const softer = floor(`${CONTRACT}probe:\n  sharpness:\n    max_stretch: 2\n    screens: ["1728x1117@2"]\n    ignore: [.hero]\n`).join("\n");
    for (const why of ["max_stretch rose from 1.25 to 2", "no longer measures 2560x1440@1, 390x844@3", 'zoom for ".map" fell from 2 to 1', 'now ignores ".hero"']) expect(softer).toContain(why);
  });
});
