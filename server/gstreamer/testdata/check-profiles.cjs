// Run with Node 22+, ffprobe and ffmpeg against a disposable single-file test server only.
const { execFileSync } = require('node:child_process')
const assert = require('node:assert/strict')
;(async () => {
  const base = 'http://127.0.0.1:8090'
  const items = await (
    await fetch(base + '/torrents', { method: 'POST', body: JSON.stringify({ action: 'list' }) })
  ).json()
  assert.equal(items.length, 1, 'Use a dedicated, single-fixture test server')
  const [t] = items
  assert.equal(t.title, 'source.mp4')
  const root = base + '/gst/' + t.hash + '/'
  const get = async (url) => {
    assert.equal(new URL(url).origin, base)
    const r = await fetch(url, { redirect: 'error', signal: AbortSignal.timeout(40000) })
    if (!r.ok) throw new Error('HTTP ' + r.status + ' ' + new URL(url).pathname.split('/').pop())
    return Buffer.from(await r.arrayBuffer())
  }
  const variants = JSON.parse(await get(root + 'profiles?index=1')).profiles
  assert.deepEqual(
    variants.map((x) => [x.width, x.height]),
    [
      [5120, 2560],
      [3840, 1920],
      [2560, 1280],
      [1920, 960],
      [1280, 640],
      [854, 426],
    ]
  )
  const masterURLFor = (id, sid) => {
    const url = new URL('master.m3u8', root)
    url.search = new URLSearchParams({ index: '1', audio: '0', profile: id })
    if (sid) url.searchParams.set('sid', sid)
    return url
  }
  const videoURLFor = async (url) =>
    new URL((await get(url)).toString().split('\n').find((line) => line.includes('video.m3u8')), url)
  const response = await fetch(masterURLFor('unknown-profile'), {
    redirect: 'error',
    signal: AbortSignal.timeout(40000),
  })
  assert.equal(response.status, 400)

  const taskID = (url) => url.pathname.split('/')[2]
  const ownedTasks = new Set()
  try {
    const sameViewerURL = masterURLFor(variants[0].id, 'fixture-first')
    const first = taskID(await videoURLFor(sameViewerURL))
    ownedTasks.add(first)
    const reopened = taskID(await videoURLFor(sameViewerURL))
    ownedTasks.add(reopened)
    assert.equal(reopened, first)

    const response = await fetch(masterURLFor(variants[0].id, 'fixture-second'), {
      redirect: 'error',
      signal: AbortSignal.timeout(40000),
    })
    assert.equal(response.status, 503)
    assert.equal(response.headers.get('Retry-After'), '2')
  } finally {
    for (const id of ownedTasks) {
      await get(base + '/gst/remove?id=' + encodeURIComponent(id))
    }
  }

  const anonymousURL = masterURLFor(variants[0].id)
  const opened = []
  for (let attempt = 0; attempt < 2; attempt++) {
    const id = taskID(await videoURLFor(anonymousURL))
    try {
      opened.push(id)
    } finally {
      await get(base + '/gst/remove?id=' + encodeURIComponent(id))
    }
  }
  assert.notEqual(opened[0], opened[1])

  let failed = 0
  for (const v of variants) {
    let task
    const dir = require('node:fs').mkdtempSync(
      require('node:path').join(require('node:os').tmpdir(), 'profile-test-')
    )
    try {
      const clock = Date.now()
      const url = await videoURLFor(masterURLFor(v.id))
      task = taskID(url)
      const list = (await get(url)).toString()
      const parts = list.split('\n').filter((x) => x.startsWith('seg/'))
      let packets = [await get(new URL('init.mp4?audio=0', url))],
        times = []
      for (const part of parts) {
        packets.push(await get(new URL(part, url)))
        times.push((Date.now() - clock) / 1000)
      }
      const fs = require('node:fs'),
        file = require('node:path').join(dir, 'output.mp4')
      fs.writeFileSync(file, Buffer.concat(packets), { flag: 'wx' })
      const meta = JSON.parse(
        execFileSync(
          'ffprobe',
          [
            '-v',
            'error',
            '-count_packets',
            '-show_entries',
            'stream=nb_read_packets,codec_name,width,height,avg_frame_rate,channels,profile',
            '-of',
            'json',
            file,
          ],
          { timeout: 30000 }
        )
      ).streams
      const vid = meta.find((s) => s.width),
        audio = meta.find((s) => s.channels)
      console.log(
        v.id,
        vid.nb_read_packets,
        times,
        vid.width,
        vid.height,
        vid.codec_name,
        vid.avg_frame_rate,
        audio.codec_name
      )
      assert.equal(vid.width, v.width)
      assert.equal(vid.height, v.height)
      assert.equal(vid.codec_name, v.codec === 'hevc' ? 'hevc' : 'h264')
      assert.equal(audio.codec_name, 'aac')
      assert.equal(parts.length, 6)
      assert.equal(Number(vid.nb_read_packets), 360)
      assert.equal(vid.avg_frame_rate, '30/1')
      assert.equal(audio.channels, 2)
      execFileSync(
        'ffmpeg',
        [
          '-nostdin',
          '-v',
          'error',
          '-xerror',
          '-threads',
          '3',
          '-i',
          file,
          '-map',
          '0:v',
          '-map',
          '0:a',
          '-f',
          'null',
          '-',
        ],
        { timeout: 50000 }
      )
      console.log('decode OK')
    } catch (e) {
      failed++
      console.log(v.id, e.signal, String(e.message).slice(0, 220))
    } finally {
      require('node:fs').rmSync(dir, { recursive: true, force: true })
      if (task) await fetch(base + '/gst/remove?id=' + task)
    }
  }
  console.log('failed', failed)
  process.exitCode = failed ? 1 : 0
})().catch((e) => {
  console.error(e.message)
  process.exitCode = 1
})
