// gatewayAddress returns the address App Runner assigns to a managed bridge:
// the first host address of the IPv4 CIDR, which is not always ".1" (for
// example 172.22.0.4/30 uses 172.22.0.5). It returns '' for invalid input.
export function gatewayAddress(cidr: string): string {
  const match = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\/(\d{1,2})$/.exec(cidr.trim())
  if (!match) return ''
  const octets = match.slice(1, 5).map(Number)
  const bits = Number(match[5])
  if (octets.some((octet) => octet > 255) || bits > 30) return ''
  const address = octets.reduce((value, octet) => value * 256 + octet, 0)
  const mask = bits === 0 ? 0 : (0xffffffff << (32 - bits)) >>> 0
  const gateway = ((address & mask) >>> 0) + 1
  return [24, 16, 8, 0].map((shift) => (gateway >>> shift) & 255).join('.')
}
