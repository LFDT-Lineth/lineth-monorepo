package lineth.da

import org.assertj.core.api.Assertions.assertThatThrownBy

/** [call] throws an exception whose `errorType` is [type] and whose message contains [message]. */
fun expectError(type: Enum<*>, message: String = "", call: () -> Unit) {
  assertThatThrownBy(call)
    .hasFieldOrPropertyWithValue("errorType", type)
    .hasMessageContaining(message)
}
