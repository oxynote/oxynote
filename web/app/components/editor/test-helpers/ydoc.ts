import * as Y from "yjs"

export function paragraphElem(text: string): Y.XmlElement {
	const elem = new Y.XmlElement("paragraph")
	elem.insert(0, [new Y.XmlText(text)])

	return elem
}

export function makeYdoc(...texts: string[]): Y.Doc {
	const ydoc = new Y.Doc()
	ydoc.getXmlFragment("content").insert(0, texts.map(paragraphElem))

	return ydoc
}
