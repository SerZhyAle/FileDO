// Package diskvolume is the access to a volume that filedoserv needs: which
// volumes to index, folder listings by ID, the change journal, a walker and the
// access check of a folder's security descriptor. It returns errors, never ends
// the program, writes nothing to the console and keeps no handle on a volume
// after a call has returned, so that a volume can always be dismounted.
package diskvolume
