# Local scheduler fix

Base: github.com/tsynik/torrent v1.2.35, module checksum
`h1:RDKuA+7HmMiQu5osgkaIhnuFTwR19pgZ7B/vxAAQh4E=`.
The original MPL-2.0 LICENSE and source files are retained.

`connection.go`: stop both piece and chunk selection as soon as the peer's
request window is full. Previously the inner callback stopped but the outer
iterator scanned the rest of the torrent under the client write lock. With
full-torrent priorities this delayed status readers and the web interface.

`request_queue_limit_test.go` is the regression test. Run from server/:

    go test -tags nosqlite github.com/anacrolix/torrent -run 'TestFullRequestWindow|TestChokeGuard' -count=1

The local go.mod replacement applies to CLI, CI, and Docker builds without
editing the module cache or needing an external fork. Remove the replacement
when the dependency includes an equivalent verified fix.
