import { describe, expect, it } from 'vitest'

import { gatewayAddress } from './subnet'

describe('gatewayAddress', () => {
  it('uses the first host address of the subnet', () => {
    expect(gatewayAddress('192.168.100.0/24')).toBe('192.168.100.1')
    expect(gatewayAddress('172.22.0.4/30')).toBe('172.22.0.5')
    expect(gatewayAddress('172.22.0.9/28')).toBe('172.22.0.1')
    expect(gatewayAddress('10.200.0.0/8')).toBe('10.0.0.1')
  })

  it('rejects ranges App Runner cannot manage', () => {
    expect(gatewayAddress('')).toBe('')
    expect(gatewayAddress('172.22.0.0/31')).toBe('')
    expect(gatewayAddress('300.0.0.0/24')).toBe('')
    expect(gatewayAddress('fd00::/64')).toBe('')
  })
})
