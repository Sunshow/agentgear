import { useState } from 'react'
import { useConnectionStore } from '../../store/connection-store'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '../ui/tabs'
import { PageContainer } from '../layout/PageContainer'
import { Button } from '../ui/dialog'
import { ProtocolView } from './ProtocolView'
import { TagGroup } from '../ui/tag-group'

export function Inspector() {
  const { selectedId, connections } = useConnectionStore()
  const connection = connections.find((c) => c.id === selectedId)
  const [showTransformedRequest, setShowTransformedRequest] = useState(false)
  const [showTransformedResponse, setShowTransformedResponse] = useState(false)

  if (!connection) {
    return (
      <div className="flex h-full items-center justify-center text-muted-foreground">
        <p className="text-sm">Select a connection to inspect</p>
      </div>
    )
  }

  return (
    <div className="flex h-full flex-col">
      <div className="border-b p-3">
        <h2 className="text-sm font-medium">
          {connection.method} {connection.path}
        </h2>
        <p className="mt-1 text-xs text-muted-foreground">
          Session: {connection.session_id} | Sequence: #{connection.sequence}
        </p>
      </div>

      <Tabs defaultValue="request" className="flex flex-1 flex-col overflow-hidden">
        <TabsList className="mx-3 mt-2 w-fit">
          <TabsTrigger value="request">Request</TabsTrigger>
          <TabsTrigger value="response">Response</TabsTrigger>
          <TabsTrigger value="protocol">Protocol</TabsTrigger>
          <TabsTrigger value="tags">Tags & Mappings</TabsTrigger>
        </TabsList>

        <TabsContent value="request" className="flex-1 overflow-hidden">
          <PageContainer className="p-3">
            <div className="space-y-4">
              <Section title="Headers" onCopy={() => copyToClipboard(connection.request_headers)}>
                <JsonView data={connection.request_headers} />
              </Section>
              <Section 
                title="Body" 
                onCopy={() => copyToClipboard(tryParseJson(
                  showTransformedRequest && connection.transformed_request_body 
                    ? connection.transformed_request_body 
                    : connection.request_body
                ))}
              >
                {connection.transformed_request && (
                  <div className="mb-2 flex gap-2">
                    <Button 
                      variant={!showTransformedRequest ? "default" : "outline"}
                      onClick={() => setShowTransformedRequest(false)}
                      className="h-7 px-3 text-xs"
                    >
                      Original
                    </Button>
                    <Button 
                      variant={showTransformedRequest ? "default" : "outline"}
                      onClick={() => setShowTransformedRequest(true)}
                      className="h-7 px-3 text-xs"
                    >
                      Transformed
                    </Button>
                  </div>
                )}
                <JsonView data={tryParseJson(
                  showTransformedRequest && connection.transformed_request_body 
                    ? connection.transformed_request_body 
                    : connection.request_body
                )} />
              </Section>
            </div>
          </PageContainer>
        </TabsContent>

        <TabsContent value="response" className="flex-1 overflow-hidden">
          <PageContainer className="p-3">
            <div className="space-y-4">
              <Section title="Status">
                <p className="text-sm">{connection.response_status || 'N/A'}</p>
              </Section>
              <Section title="Headers" onCopy={() => copyToClipboard(connection.response_headers)}>
                <JsonView data={connection.response_headers} />
              </Section>
              <Section 
                title="Body" 
                onCopy={() => copyToClipboard(tryParseJson(
                  showTransformedResponse && connection.transformed_response_body 
                    ? connection.transformed_response_body 
                    : connection.response_body
                ))}
              >
                {connection.transformed_response && (
                  <div className="mb-2 flex gap-2">
                    <Button 
                      variant={!showTransformedResponse ? "default" : "outline"}
                      onClick={() => setShowTransformedResponse(false)}
                      className="h-7 px-3 text-xs"
                    >
                      Original
                    </Button>
                    <Button 
                      variant={showTransformedResponse ? "default" : "outline"}
                      onClick={() => setShowTransformedResponse(true)}
                      className="h-7 px-3 text-xs"
                    >
                      Transformed
                    </Button>
                  </div>
                )}
                <JsonView data={tryParseJson(
                  showTransformedResponse && connection.transformed_response_body 
                    ? connection.transformed_response_body 
                    : connection.response_body
                )} />
              </Section>
            </div>
          </PageContainer>
        </TabsContent>

        <TabsContent value="protocol" className="flex-1 overflow-hidden">
          <PageContainer className="p-3">
            <ProtocolView parsedData={connection.parsed_data} />
          </PageContainer>
        </TabsContent>

        <TabsContent value="tags" className="flex-1 overflow-hidden">
          <PageContainer className="p-3">
            <div className="space-y-4">
              <Section title="Routing Decision">
                {connection.route_action ? (
                  <div className="rounded-md border bg-muted/30 p-2.5 text-xs space-y-1">
                    <div>
                      <span className="text-muted-foreground">Action: </span>
                      <span className="font-semibold uppercase">{connection.route_action}</span>
                    </div>
                    {connection.matched_route && (
                      <div>
                        <span className="text-muted-foreground">Matched Rule: </span>
                        <code>{connection.matched_route}</code>
                      </div>
                    )}
                    {connection.target_name && (
                      <div>
                        <span className="text-muted-foreground">Target: </span>
                        <code>{connection.target_name}</code>
                      </div>
                    )}
                    {connection.target_upstream && (
                      <div>
                        <span className="text-muted-foreground">Upstream URL: </span>
                        <code className="break-all">{connection.target_upstream}</code>
                      </div>
                    )}
                  </div>
                ) : (
                  <p className="text-sm text-muted-foreground">Default gateway forwarding</p>
                )}
              </Section>
              <Section title={`Tags (${connection.tags?.length || 0})`}>
                {connection.tags && connection.tags.length > 0 ? (
                  <TagGroup tags={connection.tags} showLabels={true} size="sm" />
                ) : (
                  <p className="text-sm text-muted-foreground">No tags</p>
                )}
              </Section>
              <Section title={`Request Mappings (${connection.applied_request_transformers?.length || 0})`}>
                {connection.applied_request_transformers && connection.applied_request_transformers.length > 0 ? (
                  <div className="flex flex-wrap gap-2">
                    {connection.applied_request_transformers.map((name, idx) => (
                      <span
                        key={idx}
                        className="inline-flex items-center rounded-md bg-blue-500/10 px-2 py-1 text-xs font-medium text-blue-500"
                      >
                        {name}
                      </span>
                    ))}
                  </div>
                ) : (
                  <p className="text-sm text-muted-foreground">No request mappings applied</p>
                )}
              </Section>
              <Section title={`Response Mappings (${connection.applied_response_transformers?.length || 0})`}>
                {connection.applied_response_transformers && connection.applied_response_transformers.length > 0 ? (
                  <div className="flex flex-wrap gap-2">
                    {connection.applied_response_transformers.map((name, idx) => (
                      <span
                        key={idx}
                        className="inline-flex items-center rounded-md bg-green-500/10 px-2 py-1 text-xs font-medium text-green-500"
                      >
                        {name}
                      </span>
                    ))}
                  </div>
                ) : (
                  <p className="text-sm text-muted-foreground">No response mappings applied</p>
                )}
              </Section>
            </div>
          </PageContainer>
        </TabsContent>
      </Tabs>
    </div>
  )
}

function Section({ title, children, onCopy }: { title: string; children: React.ReactNode; onCopy?: () => void }) {
  return (
    <div>
      <div className="mb-2 flex items-center gap-2">
        <h3 className="text-xs font-medium uppercase text-muted-foreground">{title}</h3>
        {onCopy && (
          <Button
            variant="outline"
            onClick={onCopy}
            className="h-6 px-2 text-xs transition-all hover:bg-primary hover:text-primary-foreground active:scale-95"
          >
            Copy
          </Button>
        )}
      </div>
      {children}
    </div>
  )
}

function copyToClipboard(data: unknown) {
  const text = typeof data === 'string' ? data : JSON.stringify(data, null, 2)
  navigator.clipboard.writeText(text || '')
}

function JsonView({ data }: { data: unknown }) {
  if (!data) {
    return <p className="text-sm text-muted-foreground">Empty</p>
  }

  const content = typeof data === 'string' ? data : JSON.stringify(data, null, 2)
  const lineCount = content.split('\n').length

  return (
    <textarea
      readOnly
      value={content}
      className="w-full resize-none rounded bg-muted p-2 text-xs font-mono focus:outline-none"
      rows={Math.min(lineCount, 25)}
    />
  )
}

function tryParseJson(data: unknown): unknown {
  if (typeof data === 'string') {
    try {
      return JSON.parse(data)
    } catch {
      return data
    }
  }
  if (data instanceof Uint8Array) {
    try {
      const str = new TextDecoder().decode(data)
      return JSON.parse(str)
    } catch {
      return new TextDecoder().decode(data)
    }
  }
  return data
}
