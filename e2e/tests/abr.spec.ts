import { baseURL, expect, sameOrigin, signIn, test } from './fixtures'

test('ABR publishes source passthrough and lower renditions for the 720p test publisher', async ({
  playwright,
}) => {
  test.setTimeout(90_000)
  const admin = await playwright.request.newContext({ baseURL })
  const viewer = await playwright.request.newContext({ baseURL })
  try {
    const headers = { ...sameOrigin, 'X-CSRF-Token': await signIn(admin) }
    const streams = (await (await admin.get('/api/v1/streams')).json()) as {
      id: number
      name: string
    }[]
    let id = streams.find((stream) => stream.name === 'test')?.id
    if (!id) {
      const created = await admin.post('/api/v1/streams', { headers, data: { name: 'test' } })
      expect(created.status(), await created.text()).toBe(201)
      id = ((await created.json()) as { id: number }).id
    }
    const stream = `/api/v1/streams/${String(id)}`
    const master = '/abr/test/master.m3u8'
    const enabled = await admin.patch(stream, {
      headers,
      data: { abr_enabled: true, public: true },
    })
    expect(enabled.status(), await enabled.text()).toBe(200)
    await expect
      .poll(
        async () => {
          const response = await viewer.get(master)
          return response.ok() ? (await response.text()).match(/RESOLUTION=\d+x\d+/g) : null
        },
        { timeout: 65_000, intervals: [1000] },
      )
      .toEqual(['RESOLUTION=1280x720', 'RESOLUTION=854x480', 'RESOLUTION=640x360'])
    const variant = await viewer.get('/abr/test/v1.m3u8')
    expect(variant.status()).toBe(200)
    expect(await variant.text()).toContain('#EXTINF:')
    const privateStream = await admin.patch(stream, { headers, data: { public: false } })
    expect(privateStream.status()).toBe(200)
    expect((await viewer.get(master)).status()).toBe(404)
    expect((await admin.get(master)).status()).toBe(200)
  } finally {
    await viewer.dispose()
    await admin.dispose()
  }
})
