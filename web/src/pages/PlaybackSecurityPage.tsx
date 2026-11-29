import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { z } from 'zod'

import { request, requestNoContent } from '@/api/client'
import { fieldClass } from '@/components/config/SettingsForm'
import { CopyButton } from '@/components/CopyButton'
import { Button } from '@/components/ui/button'

const endpoint = '/api/v1/playback-security'
const policySchema = z.object({
  domains: z.array(z.string()),
  links: z.array(
    z.object({
      name: z.string(),
      public: z.boolean(),
      hls: z.string(),
      abr: z.string().optional(),
    }),
  ),
})

export function PlaybackSecurityPage() {
  const client = useQueryClient()
  const settings = useQuery({
    queryKey: ['playback-security'],
    queryFn: ({ signal }) => request('GET', endpoint, policySchema, undefined, signal),
  })
  const [draft, setDraft] = useState<string | null>(null)
  const domains = draft ?? settings.data?.domains.join('\n') ?? ''
  const save = useMutation({
    mutationFn: () =>
      requestNoContent('PUT', endpoint, {
        domains: domains.split(/[\s,]+/).filter(Boolean),
      }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ['playback-security'] })
      setDraft(null)
    },
  })
  if (settings.error) return <p role="alert">{settings.error.message}</p>
  const policy = settings.data
  if (!policy) return <p>Loading playback security…</p>

  return (
    <section className="max-w-3xl space-y-6">
      <h1 className="font-heading text-2xl font-semibold">Playback Security</h1>
      <div className="space-y-3 rounded-xl border bg-card p-4">
        <label className="block space-y-1 text-sm">
          <span className="font-medium">Allowed domains</span>
          <textarea
            className={fieldClass}
            placeholder="player.example.org"
            rows={5}
            value={domains}
            onChange={(event) => {
              setDraft(event.target.value)
            }}
          />
        </label>
        <p className="text-sm text-muted-foreground">
          Enter one website domain per line. Include its port if it uses a nonstandard port.
        </p>
        <Button
          disabled={draft === null || save.isPending}
          onClick={() => {
            save.mutate()
          }}
        >
          Save domains
        </Button>
        {save.error && <p role="alert">{save.error.message}</p>}
        {save.isSuccess && <p role="status">Playback security saved.</p>}
      </div>
      <div className="space-y-3 rounded-xl border bg-card p-4">
        <h2 className="font-medium">Stream playlist links</h2>
        {policy.links.length === 0 && <p>No streams yet.</p>}
        <p className="text-sm text-muted-foreground">
          Private streams require a playback credential or an authorized session.
        </p>
        {policy.links.map((link) => (
          <div key={link.name} className="flex flex-wrap items-center gap-2 text-sm">
            <span className="min-w-36">
              {link.name}
              {!link.public && ' (private)'}
            </span>
            <CopyButton label="source HLS URL" text={link.hls} />
            {link.abr && <CopyButton label="adaptive HLS URL" text={link.abr} />}
          </div>
        ))}
      </div>
    </section>
  )
}
