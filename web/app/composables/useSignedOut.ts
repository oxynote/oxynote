// useSignedOut tells whether the user signed out in this tab. The page they
// left can still redirect to login, and that must not carry its address to
// the next user.
export default function () {
	return useState("signed-out", () => false)
}
