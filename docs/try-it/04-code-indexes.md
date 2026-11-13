# Try it: code indexes delivered through your own storage

**What you'll see:** how the engine gets the facts about your code without ever being given access to your repository.

In real use, your CI system describes the code on every commit. That description is called a **code index**. CI uploads it to a storage bucket that you own, and the engine picks up new ones by itself. Here you'll do the same on your computer:

- A private storage bucket runs locally. It works like Amazon S3.
- A "ci" step builds an index of the demo shop's code and uploads it.
- The engine notices the new index within seconds, checks that it is complete and unaltered, and starts using it.

**Time:** about 15 minutes.

**You don't need to know how to program.** You'll copy and paste a few commands.

---

## 1. One-time setup

If you followed an earlier guide, you're already set up. Skip to step 2.

Otherwise, do **section 1 of [guide 1](01-live-linking.md#1-one-time-setup)**: install Docker Desktop, download the code and open a terminal in the `tomosu-main` folder.

If you downloaded the code before this guide existed, download it again: the engine has changed.

## 2. Start everything, with a storage bucket

If an earlier demo is still running, stop it first:

```
docker compose -f demo/docker-compose.yml down
```

Then start the demo together with the bucket:

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.indexes.yml up -d --build
```

The first time, this takes a few minutes. When the terminal shows your prompt again, everything is running.

## 3. See what the engine knows now

Open <http://127.0.0.1:7600/api/runtime/status> in your browser.

Use Firefox, or Chrome's "pretty-print" box, to read it comfortably. Find `"code_indexes"`. It lists two indexes, `shop.json` and `partners.json`. The engine built these itself when it started, as in the earlier guides.

Find `"code_index_pull"` too. It says which bucket the engine watches (`s3://code-indexes/demo`) and that nothing has been downloaded yet: the bucket is empty.

## 4. Do what CI does: build an index and upload it

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.indexes.yml run --rm ci
```

You'll see two lines like these:

```
indexed … files (… sites) at demo-2 into /tmp/packages/demo-shop@demo-2.manifest.json (… bytes compressed)
uploaded   demo-shop@demo-2
1 uploaded (… bytes), 0 already stored, 0 failed → s3://code-indexes/demo
```

The index for the shop at version `demo-2` is now in the bucket. It is compressed, and it comes with a small "manifest" that records its fingerprint. The fingerprint lets the engine detect an incomplete or altered upload.

## 5. Watch the engine pick it up

Wait about 15 seconds, then reload <http://127.0.0.1:7600/api/runtime/status>.

- `"code_index_pull"` now lists `demo-shop@demo-2` under `"downloaded"`.
- `"code_indexes"` now lists **three** indexes. The new one is `demo-shop@demo-2.manifest.json`, with commit `demo-2`.

Nobody restarted the engine, and the engine never saw the shop's source code.

## 6. Upload the same thing again

Run the command from step 4 again. This time it says:

```
unchanged  demo-shop@demo-2
0 uploaded (0 bytes), 1 already stored, 0 failed
```

The same commit always produces the same index, so nothing is uploaded twice. This makes it safe for CI to retry a failed job.

## 7. Upload a newer version

```
COMMIT=demo-3 docker compose -f demo/docker-compose.yml -f demo/docker-compose.indexes.yml run --rm ci
```

On Windows PowerShell, run these two lines instead:

```
$env:COMMIT="demo-3"
docker compose -f demo/docker-compose.yml -f demo/docker-compose.indexes.yml run --rm ci
```

About 15 seconds later, the status page shows `demo-shop@demo-3` as well.

## 8. Look inside the bucket (optional)

Open <http://127.0.0.1:9090/code-indexes?list-type=2> in your browser. This is the bucket's own listing, in the format Amazon S3 uses.

Each version appears as two files under `demo/`:

- `.json.gz` is the index.
- `.manifest.json` is its description and fingerprint.

## What "working" looks like

- The `ci` step says `1 uploaded` the first time and `1 already stored` when repeated.
- Within about 15 seconds, the engine lists the new index under `code_indexes`, with no restart.
- The bucket lists two files per version.

## Reset

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.indexes.yml down -v
```

This removes the demo, the engine's data and the bucket.

The local bucket here is a stand-in that accepts any credentials. Your real bucket checks them; see the storage table in the guide linked below.

## In real use

Your CI runs the same two commands, against your own bucket (Amazon S3, Google Cloud Storage, Azure Blob Storage or any S3-compatible store). With GitHub, the bundled action does it in one step. See [Code indexes: build, publish, pull](../code-indexes.md).
