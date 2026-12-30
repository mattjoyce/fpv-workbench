# The explorer on Unraid

`workbench serve` in a container, beside the disks. This is step 1 of card 9: the viewer only, with no job API.

This image has not been built or run anywhere yet, and nothing here has been run on Unraid, so check the paths and menu names on the box. The CI job that builds, tests and publishes the image is in `deploy/docker/image.workflow.yml` and is not active until it is moved to `.github/workflows/image.yml`.

The explorer has no login. Anyone on the LAN who reaches port 8810 can see the sessions and play the clips. Do not forward the port from the router.

## What you provide

- The reader token for Anam, in a file on the server. It is the only secret.
- Anam's Tailscale IPv4 address (`http://<unraid-tailnet>:8807`). Even on the same Unraid host, the `anam_fpv` container publishes on the Tailscale address only — not loopback or the LAN.
- The data share, assumed to be `/mnt/user/Projects/fpv`.
- A pool for the cache, assumed to be `/mnt/cache`. Allow about 400 MB for each clip.

## 1. Folders, config and token

In the Unraid terminal. The two files are fetched from `main`, so before the merge put the branch name in `repo` where `main` is.

```sh
ls /mnt                              # the pool is "cache" unless yours is named otherwise
ls /mnt/user/Projects/fpv/flights    # the session folders

mkdir -p /mnt/cache/appdata/fpv-workbench/cache
cd /mnt/cache/appdata/fpv-workbench
repo=https://raw.githubusercontent.com/mattjoyce/fpv-workbench/main/deploy/docker
curl -fsSLo compose.yaml $repo/compose.yaml
curl -fsSLo config.yaml $repo/config.yaml

nano config.yaml      # replace <unraid-tailnet> with Unraid's Tailscale IPv4 address
nano reader.token     # paste the reader token, one line, and save
# The token is sent to anam_url on every refresh. Over plain http on the LAN it
# can be read there, so use a tailnet or https address if that matters.

chown -R 99:100 /mnt/cache/appdata/fpv-workbench
chmod 400 reader.token
```

The `appdata` share must keep its files on the pool. If the mover sends them to the array, these `/mnt/cache` paths go empty.

The container runs as `99:100` (`nobody:users`). It must be able to read the data share; `doctor` in step 4 only checks that it can list `flights/`, so a session or clip it cannot read shows up later, in `extract` or when the video is opened.

## 2. The image

Build it on the server, under the name `compose.yaml` uses (before a merge, put the branch name where `main` is):

```sh
mkdir -p /tmp/fpv-src
curl -fsSL https://github.com/mattjoyce/fpv-workbench/archive/main.tar.gz | tar xz -C /tmp/fpv-src --strip-components=1
docker build -f /tmp/fpv-src/deploy/docker/Dockerfile -t ghcr.io/mattjoyce/fpv-workbench:main /tmp/fpv-src
```

Once the image job is active, a merge to `main` publishes that name and no build is needed. GitHub may make a new package private. If the pull is refused, set it to public once: GitHub, your profile, Packages, `fpv-workbench`, Package settings, Change visibility.

## 3. Start it

With the Compose Manager Plus plugin (Apps, search for it):

1. Docker, Compose, Add Stack. Name it `fpv-workbench`.
2. In the editor, paste `compose.yaml` into the Compose tab and save.
3. Compose Up.

If any path differs from the assumed ones, set it in the stack's ENV tab. These are the names and their defaults:

```sh
FPV_DATA=/mnt/user/Projects/fpv
FPV_CACHE=/mnt/cache/appdata/fpv-workbench/cache
FPV_CONFIG=/mnt/cache/appdata/fpv-workbench/config.yaml
FPV_TOKEN_FILE=/mnt/cache/appdata/fpv-workbench/reader.token
FPV_PORT=8810
```

`FPV_CACHE` must never be inside the data share, including the share's copy under a pool path such as `/mnt/cache/Projects`. The container cannot tell that the two are the same files, and it writes to the cache.

Without the plugin, this one line does the same as the compose file:

```sh
docker run -d --name fpv-workbench --init --restart unless-stopped --stop-timeout 20 --user 99:100 --read-only --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges:true -p 8810:8810 --mount type=bind,src=/mnt/user/Projects/fpv,dst=/mnt/Projects/fpv,readonly --mount type=bind,src=/mnt/cache/appdata/fpv-workbench/cache,dst=/cache --mount type=bind,src=/mnt/cache/appdata/fpv-workbench/config.yaml,dst=/config/config.yaml,readonly --mount type=bind,src=/mnt/cache/appdata/fpv-workbench/reader.token,dst=/run/secrets/anam_reader.token,readonly ghcr.io/mattjoyce/fpv-workbench:main
```

Either way a missing data folder, config or token stops the start. Docker does not make an empty one.

## 4. Check it

```sh
docker exec fpv-workbench workbench doctor
```

Every line should pass. Then open `http://<server-name>:8810/`. If the container keeps restarting, `docker logs fpv-workbench` says why.

## 5. Fill the cache

`serve` finds its cache at `cache_dir` (`/cache`, which is your `FPV_CACHE` folder) and marks an empty folder as its own when it first starts. A new machine starts with an empty cache, and the ThinkPad's cannot be copied over, because the cache keys name the tools that made each entry.

| What | How it gets into the cache |
|---|---|
| Session list and page | Nothing to do. They come from Anam, read into memory. |
| Video | `serve` remuxes a clip when it is first opened. `remux` does it ahead. |
| Stick and telemetry charts, quality lanes | Only `extract`. `serve` never starts a decode. |

Both commands run in the container. `extract` reads the session folder, which is mounted read only, and writes only the cache. Run them for each session you want, named as its folder under `flights/`:

```sh
docker exec fpv-workbench workbench extract 2026-12-12-peace-park
docker exec fpv-workbench workbench remux 2026-12-12-peace-park
```

`extract` measures every frame of every clip, so it takes a while and keeps the cores busy. It runs one job at a time and shares that slot with `serve`. If its report says a job was skipped because another holds the heavy slot, run it again; what is done is not redone.

`docker exec fpv-workbench workbench cache show` gives the size.

## Updating

Build the image again as in step 2, or pull it once it is published, and bring the stack up again (the plugin's Update, or `up -d`). A new image can carry a newer `ffmpeg` from Debian, or a decoder built by a newer compiler. Either changes the cache keys, so if charts or lanes are gone, run `extract` again. `workbench cache prune --older-than 720h` removes old entries.

After you replace the token file or edit the config, restart the container. If `doctor` or the log says the heavy worker is down, restart it too.

## Tailscale (optional)

Not tried. If Unraid itself runs Tailscale, port 8810 should answer on the server's tailnet address as it does on the LAN. To serve the tailnet only, use `network_mode: host` in place of `ports`, and `listen_address: tailnet:8810` in the config. A sidecar that gives the container its own tailnet name, as card 9 sketches, is not set up here.

The container also has to reach Anam. Because `anam_fpv` is published on Unraid's Tailscale address only (not loopback or the LAN), `anam_url` must use that Tailscale IPv4 address even when both containers run on the same Unraid box; if `doctor` cannot reach it from Docker's default bridge network, switch to `network_mode: host`. Appdata.Backup restarts containers on Unraid early on Mondays, so a brief Anam outage then is normal (`serve` stays up and reconnects on the next refresh).

## 6. Remote command channel (`/api/v2/jobs`)

To run `extract`, `align`, `events`, `quality`, `propose`, `remux`, `clean`,
`status`, `explain`, `doctor`, and `cache` from another machine over the
tailnet without SSHing into Unraid:

1. Generate a random bearer token on Unraid (e.g. `openssl rand -hex 32`),
   save it owned by `99:100` mode `0400`, and mount it read-only into the
   container at `/run/secrets/workbench_jobs.token`.
2. Set `jobs_token_file: /run/secrets/workbench_jobs.token` in the container's
   `config.yaml`.
3. If remote `propose` should write proposal files to `anam/out`, mount only
   `anam/out` read-write (`/mnt/user/Projects/fpv/anam/out:/mnt/Projects/fpv/anam/out:rw`)
   while keeping the rest of `/mnt/Projects/fpv` mounted read-only so `flights/`
   and evidence stay immutable.
4. Copy the same token file to `~/.config/secrets/fpv-workbench/jobs.token`
   (mode `0600`) on each client machine and invoke:

```sh
workbench --remote http://<unraid-tailnet>:8810 doctor --json
workbench --remote http://<unraid-tailnet>:8810 extract 2026-12-12-peace-park
workbench --remote http://<unraid-tailnet>:8810 propose 2026-12-12-peace-park --dry-run
```

The explorer viewer stays open on the tailnet with no login; only `/api/v2/jobs`
requires the bearer token. See [docs/api-v2.md](api-v2.md) for the exact route
and allow-list contract.

## 7. Cleaner Studio, SHA-256 sidecars, and embedded Ductile queue

The container image embeds a minimal, internal-use-only Ductile runner
(Posture 1, loopback `127.0.0.1:8081` only) for queuing full `clean` and `hash`
jobs from the **Studio** tab.

1. Create NVMe directories owned by `99:100` alongside `cache`:
   `profiles` (read-write for saving custom profiles), `sha256` (outside
   `data_root`, holds stat-validated SHA-256 sidecars), and `ductile` (holds
   Ductile's SQLite queue DB and auto-bootstrapped loopback API token).
2. Mount them at `/profiles`, `/sha256`, and `/ductile` (read-write). Keep
   `/mnt/Projects/fpv` mounted read-only.
3. Add to `config.yaml`:

```yaml
profiles_dir: /profiles
sha256_dir: /sha256
queue_url: http://127.0.0.1:8081
queue_token_file: /ductile/api.token
```

On first start with `/ductile` mounted writable, the container entrypoint
auto-bootstraps an internal age key, vault, and loopback API token in
`/ductile/`, starts Ductile on `127.0.0.1:8081`, and starts `workbench serve`.
If `/ductile` is not mounted, Ductile is skipped and `workbench serve` runs
normally with queue features marked unavailable.
