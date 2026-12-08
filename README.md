# livestream-backend

Backend Go + MediaMTX untuk live streaming WebRTC **satu-ke-banyak**: 1 broadcaster (WHIP), banyak penonton (WHEP).
Latensi rendah, **tanpa transcoding, tanpa rekaman**, jalan di VPS kecil di balik NAT + Docker + Traefik.

- Frontend (Vercel): https://github.com/d-arsya/livestream-frontend → https://pantau.arsyadkamaluddin.com (`/` penonton, `/cam` kamera)
- API + WHIP/WHEP: https://live-api.arsyadkamaluddin.com

## Struktur

```
backend-go/            API Go (stdlib saja), image FROM scratch ±7 MB
  main.go              config env, routing, middleware CORS
  handlers.go          /health, /api/config, /api/stream/status, /api/broadcast/auth, /internal/mediamtx/auth
  main_test.go         tes auth, CORS, status
  Dockerfile           multi-stage golang:alpine → scratch
infra-vps/
  docker-compose.yml   backend + mediamtx di jaringan traefik-public + label Traefik
  mediamtx.yml         WebRTC saja, record off, auth via backend
  .env.example         semua nilai yang tergantung server
  deploy.sh            build image di LOKAL → kirim ke VPS → docker compose up
```

## Arsitektur

```
Broadcaster /cam ──WHIP POST (HTTPS, Cloudflare proxied)──▶ Traefik ─▶ mediamtx:8889   /live/whip
Penonton /       ──WHEP POST (HTTPS, Cloudflare proxied)──▶ Traefik ─▶ mediamtx:8889   /live/whep
Frontend         ──/api/*, /health──────────────────────▶ Traefik ─▶ backend:8080
Media SRTP ◀────▶ 45.158.126.130:38189 udp/tcp ─NAT─▶ VPS:8189 ─docker─▶ mediamtx:38189
mediamtx ──authMethod http──▶ backend:8080/internal/mediamtx/auth   (tidak di-route Traefik)
backend  ──GET (Basic auth)──▶ mediamtx:9997/v3/paths/get/live      (hanya jaringan docker)
```

**Kenapa begini:**

- **Signaling** (offer/answer SDP) cukup HTTPS biasa, jadi lewat Cloudflare + Traefik seperti aplikasi lain.
- **Media** (audio/video SRTP) tidak bisa lewat Cloudflare proxy maupun Traefik. Media butuh 1 port UDP (+TCP cadangan) yang langsung terjangkau di IP publik NAT.
- MediaMTX mengiklankan **port listen-nya sendiri** di kandidat ICE. Karena NAT memetakan `38189 → 8189`, MediaMTX listen di **38189** di dalam container dan compose mem-publish `8189:38189`. Hasilnya klien melihat kandidat `45.158.126.130:38189`, persis port yang dibuka NAT.
- `webrtcAdditionalHosts` diisi **IP** NAT, bukan domain: `live-api` diproxy Cloudflare, jadi domainnya resolve ke IP Cloudflare.
- `webrtcIPsFromInterfaces: false` supaya IP internal docker (172.x) tidak ikut dikirim ke klien.
- Tanpa transcoding: kamera dikunci 1280×720@30fps, maks 2,5 Mbps, H.264 diutamakan, lalu MediaMTX meneruskannya apa adanya. Browser tidak membuka setelan GOP; penonton baru mendapat keyframe lewat permintaan PLI dari MediaMTX ke publisher.

## API

| Method | Path | Keterangan |
|---|---|---|
| GET | `/health` | `{"status":"ok"}` |
| GET | `/api/config` | `{whipUrl, whepUrl, iceServers}` untuk frontend |
| GET | `/api/stream/status` | `{live, since}` dari API MediaMTX (publik, tanpa jumlah penonton) |
| POST | `/api/broadcast/auth` | body `{"token":"..."}` → 200 / 401 |
| GET | `/api/broadcast/stats` | `Authorization: Bearer <token>` → `{live, viewers}` untuk halaman `/cam` |
| POST | `/api/viewer/heartbeat` | `{browser, tab}` tiap 5 detik selama tab penonton terlihat |
| POST | `/api/viewer/leave` | `{browser, tab}` saat tab disembunyikan/ditutup (sendBeacon) |

Hitungan penonton disimpan **di memori backend saja** (hilang saat restart, tanpa database):
- 1 browser = 1 penonton, berapa pun tab yang dibuka (id browser di `localStorage`).
- Hanya tab yang **terlihat** yang dihitung. Pindah tab/aplikasi atau tutup tab langsung mengurangi hitungan.
- Browser yang mati tanpa sempat kirim `leave` (umum di HP) hilang otomatis setelah 15 detik.
- Tab yang tersembunyi juga memutus video-nya supaya tidak memakan upload VPS.
| POST | `/internal/mediamtx/auth` | hook auth MediaMTX (internal saja) |

Aturan izin:
- `read` di path `live` → publik.
- `publish` di path `live` → wajib `Authorization: Bearer <BROADCAST_TOKEN>` (dikirim halaman `/cam`).
- `api` → hanya backend sendiri (Basic auth dengan token).
- Selain itu ditolak.

CORS hanya untuk origin di `FRONTEND_ORIGIN` (Vercel + `http://localhost:3000`).

## Setup langkah demi langkah

### 1. VPS NAT (panel provider)

| Forward | Ke VPS | Untuk |
|---|---|---|
| domain `live-api.arsyadkamaluddin.com` → HTTPS 443 | Traefik :443 | API + signaling WHIP/WHEP |
| `45.158.126.130:38189` **UDP** | `:8189` UDP | media WebRTC (utama) |
| `45.158.126.130:38189` **TCP** | `:8189` TCP | media WebRTC (cadangan kalau UDP diblokir) |

Kalau port NAT berubah, ubah `WEBRTC_PUBLIC_PORT` / `WEBRTC_HOST_PORT` di `.env` lalu `docker compose up -d`.

### 2. Cloudflare DNS (zone `arsyadkamaluddin.com`)

| Nama | Tipe | Isi | Proxy |
|---|---|---|---|
| `live-api` | A | `45.158.126.130` | **Proxied** (oranye). Hanya HTTPS yang lewat sini; media tidak memakai domain ini. |
| `pantau` | CNAME | target dari Vercel (`*.vercel-dns-017.com`) | **DNS only** (abu-abu), supaya Vercel bisa menerbitkan sertifikat |

Jangan arahkan media ke domain Proxied: Cloudflare proxy hanya meneruskan HTTP(S).

### 3. File di VPS (`/media/livestream/`)

```bash
ssh roja 'mkdir -p /media/livestream'
scp infra-vps/.env.example roja:/media/livestream/.env
ssh roja 'cd /media/livestream && chmod 600 .env && sed -i "s/^BROADCAST_TOKEN=.*/BROADCAST_TOKEN=$(openssl rand -hex 24)/" .env && grep BROADCAST_TOKEN .env'
```

`BROADCAST_TOKEN` adalah password untuk halaman `/cam`.

### 4. Deploy (build di lokal, bukan di VPS)

```bash
cd infra-vps
./deploy.sh roja
```

`deploy.sh` menjalankan langkah berikut:
1. `podman build` image backend di laptop.
2. `podman save | gzip | ssh roja docker load`.
3. Salin `docker-compose.yml` + `mediamtx.yml` ke VPS.
4. Set `BACKEND_TAG` di `.env`.
5. `docker compose up -d`.

Image MediaMTX resmi (`bluenviron/mediamtx:1.22.1`) di-pull langsung oleh VPS; image itu tidak di-build.

### 5. Frontend

Lihat repo frontend. Env Vercel cukup satu: `NEXT_PUBLIC_API_URL=https://live-api.arsyadkamaluddin.com`.

## Checklist verifikasi deployment

Jalankan berurutan.

**VPS**
- [ ] `ssh roja 'cd /media/livestream && docker compose ps'`: dua container `Up`.
- [ ] `ssh roja 'docker logs livestream-mediamtx 2>&1 | head'` menampilkan `listeners on :8889 (TCP/HTTP), :38189 (UDP/ICE), :38189 (TCP/ICE)`.
- [ ] `ssh roja 'ss -lntup | grep 8189'`: docker-proxy listen di 8189 udp + tcp.

**Cloudflare + Traefik**
- [ ] `curl https://live-api.arsyadkamaluddin.com/health` → `{"status":"ok"}`.
- [ ] `curl https://live-api.arsyadkamaluddin.com/api/stream/status` → `{"live":false,...}`.
- [ ] `curl -i -X POST https://live-api.arsyadkamaluddin.com/api/broadcast/auth -d '{"token":"salah"}'` → `401`.
- [ ] `curl -i -X POST https://live-api.arsyadkamaluddin.com/internal/mediamtx/auth` → bukan 200 (tidak di-route).
- [ ] `curl -sI -H 'Origin: https://evil.example' https://live-api.arsyadkamaluddin.com/health` → tidak ada `access-control-allow-origin`.

**NAT**
- [ ] Dari luar VPS: `nc -vz 45.158.126.130 38189` → connected (forward TCP benar). UDP terbukti di langkah uji kamera.

**Vercel**
- [ ] https://pantau.arsyadkamaluddin.com terbuka dengan HTTPS valid dan status "Offline".

**Uji kamera (HP / laptop)**
- [ ] Buka https://pantau.arsyadkamaluddin.com/cam, masukkan password, Nyalakan Kamera, Mulai Siaran → badge `LIVE`.
- [ ] Log MediaMTX (`ssh roja 'docker logs -f livestream-mediamtx'`): `is publishing to path 'live'` dan `stream is available and online, 2 tracks (Opus, H264)`.

**Uji banyak penonton**
- [ ] Buka https://pantau.arsyadkamaluddin.com di 2–3 device sekaligus (Wi-Fi + data seluler), muncul `LIVE` dan video berjalan.
- [ ] Tekan **Aktifkan Suara**, audio terdengar.
- [ ] Halaman `/cam` menampilkan jumlah penonton (berubah dengan efek saat ada yang masuk/keluar) dan kualitas kirim. Atau: `curl -H "Authorization: Bearer $TOKEN" https://live-api.arsyadkamaluddin.com/api/broadcast/stats`.
- [ ] Berhenti Siaran → penonton jadi `Offline`. Mulai lagi → penonton tersambung otomatis tanpa refresh.
- [ ] Debug: `chrome://webrtc-internals` → selected candidate pair remote = `45.158.126.130:38189` (udp).

## Kapasitas

Server meneruskan stream ke setiap penonton (SFU, tanpa transcoding): upload VPS ≈ 2,5 Mbps × jumlah penonton. Contoh: 20 penonton ≈ 50 Mbps. CPU MediaMTX kecil karena hanya meneruskan paket.

## Development lokal

```bash
cd backend-go && go test ./...
BROADCAST_TOKEN=0123456789abcdef0123456789abcdef MEDIAMTX_API_URL=http://localhost:9997 go run .
```
