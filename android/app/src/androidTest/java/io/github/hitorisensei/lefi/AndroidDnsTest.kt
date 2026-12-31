package io.github.hitorisensei.lefi

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidDnsTest {
    @Test
    fun answersSrvQueries() {
        val name = listOf("_v2-origintunneld", "_tcp", "argotunnel", "com")
        val question = name.flatMap { listOf(it.length.toByte()) + it.toByteArray().toList() } + listOf(0, 0, 33, 0, 1).map(Int::toByte)
        val query = byteArrayOf(0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0) + question
        val answer = AndroidDns.query(query)
        assertArrayEquals(byteArrayOf(0x12, 0x34), answer.copyOf(2))
        assertTrue(answer[2].toInt() and 0x80 != 0)
    }
}
