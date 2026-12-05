// TypeScript 7 is the native compiler and has no JavaScript API. The API client generator
// (@hey-api/openapi-ts) still calls that API, so its TypeScript peer is replaced by a real
// dependency on Microsoft's side-by-side TypeScript 6 package; everything else compiles with
// TypeScript 7. Drop this file once openapi-ts supports TypeScript 7.
module.exports = {
  hooks: {
    readPackage(pkg) {
      if (pkg.name === '@hey-api/openapi-ts') {
        if (pkg.peerDependencies) delete pkg.peerDependencies.typescript
        pkg.dependencies = { ...pkg.dependencies, typescript: 'npm:@typescript/typescript6@6.0.2' }
      }
      return pkg
    },
  },
}
