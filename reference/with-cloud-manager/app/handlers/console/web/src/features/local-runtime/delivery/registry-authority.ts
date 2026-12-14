const registryDNSLabel = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/u

export function validRegistryAuthority(authority: string) {
  const [host, port, extra] = authority.split(':')
  return extra === undefined && host.length <= 253 && host.split('.').every((part) => registryDNSLabel.test(part)) &&
    (port === undefined || (/^[1-9][0-9]{0,4}$/u.test(port) && Number(port) <= 65535)) &&
    (port !== undefined || host === 'localhost' || host.includes('.'))
}
